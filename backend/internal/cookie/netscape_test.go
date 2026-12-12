package cookie_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/cookie"
)

// Real exports mark YouTube's HttpOnly session cookies with a "#HttpOnly_"
// domain prefix; those lines are data, not comments.
func TestValidate_acceptsYoutubeSession(t *testing.T) {
	for _, prefix := range []string{"", "#HttpOnly_"} {
		ok := "# Netscape HTTP Cookie File\n" +
			prefix + ".youtube.com\tTRUE\t/\tTRUE\t1789000000\tSID\tabc\n" +
			prefix + ".youtube.com\tTRUE\t/\tTRUE\t1789000000\t__Secure-3PSID\tdef\n"
		if err := cookie.Validate(ok); err != nil {
			t.Fatalf("valid cookie (prefix %q) rejected: %v", prefix, err)
		}
	}
}

// TestParse_extensionOutput locks the peeq Companion extension's JavaScript
// serializer to this Go parser. They are two implementations of one file
// format in two languages with nothing linking them at compile time, so the
// fixture is the contract. Regenerate it with:
//
//	cd extension && node testdata/generate_fixture.js > ../backend/internal/cookie/testdata/extension_output.txt
func TestParse_extensionOutput(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "extension_output.txt"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	text := string(raw)

	// The whole point: extension output must satisfy the real validator.
	if err := cookie.Validate(text); err != nil {
		t.Fatalf("Validate rejected extension output: %v", err)
	}

	cookies, err := cookie.Parse(text)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cookies) != 9 {
		t.Fatalf("parsed %d cookies, want 9", len(cookies))
	}

	byName := make(map[string]cookie.Cookie, len(cookies))
	for _, c := range cookies {
		byName[c.Name] = c
		if c.Domain == ".google.com" {
			t.Fatal("non-YouTube cookie leaked into the serialized jar")
		}
	}

	// PREF is secure:false httpOnly:false; SAPISID is secure:true
	// httpOnly:false. Together they prove column 4 carries `secure` and not
	// `httpOnly` — the exact TubeArchivist bug this guards against.
	if byName["PREF"].Secure {
		t.Error("PREF: Secure = true, want false (column 4 is not httpOnly)")
	}
	if !byName["SAPISID"].Secure {
		t.Error("SAPISID: Secure = false, want true")
	}
	// Float expiry must arrive truncated, not rounded or mangled.
	if got := byName["PREF"].Expiry; got != 1819099943 {
		t.Errorf("PREF: Expiry = %d, want 1819099943", got)
	}
	// A session cookie carries expiry 0.
	if got := byName["YSC"].Expiry; got != 0 {
		t.Errorf("YSC: Expiry = %d, want 0", got)
	}
	// The #HttpOnly_ prefix must be stripped, leaving a clean domain.
	if got := byName["SID"].Domain; got != ".youtube.com" {
		t.Errorf("SID: Domain = %q, want %q", got, ".youtube.com")
	}

	// Real YouTube SID carries no Secure flag. Pinning it here keeps the
	// fixture honest: an over-tidy fixture is what hid the https-only
	// host_permissions bug.
	if byName["SID"].Secure {
		t.Error("SID: Secure = true, want false — the fixture has been tidied away from reality")
	}

	// The parsed Domain is identical whether or not #HttpOnly_ was emitted,
	// because Parse strips it. Assert on the raw text too, or a serializer
	// that stopped emitting the prefix would slip through this lock.
	if !strings.Contains(text, "#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t") {
		t.Error("fixture has no #HttpOnly_ prefixed line; the serializer stopped marking httpOnly cookies")
	}
}

// Every validation failure wraps ErrInvalid, so a caller can tell "the user
// pasted garbage" (a 400) from "the row could not be written" (a 500). A jar
// without a gate cookie (SID, __Secure-*PSID) is rejected.
func TestValidate_rejectsWithErrInvalid(t *testing.T) {
	for _, text := range []string{
		"not a cookie file",
		"example.com\tTRUE\t/\tFALSE\t0\tSID\tabc\n",
		".youtube.com\tTRUE\t/\tFALSE\t0\tPREF\tabc\n",
	} {
		if err := cookie.Validate(text); !errors.Is(err, cookie.ErrInvalid) {
			t.Errorf("Validate(%q) = %v, want ErrInvalid", text, err)
		}
	}
}
