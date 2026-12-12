package apitoken

import (
	"bytes"
	"strings"
	"testing"
)

// peeq_ + 43 base64url chars (32 bytes, unpadded) = 48. A short reader must
// fail rather than silently produce a weak token.
func TestGenerate(t *testing.T) {
	got, err := Generate(bytes.NewReader(bytes.Repeat([]byte{0xAB}, 32)))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !strings.HasPrefix(got, Prefix) || len(got) != 48 || strings.Contains(got, "=") {
		t.Fatalf("token %q, want %q + 43 unpadded base64url chars", got, Prefix)
	}
	if _, err := Generate(bytes.NewReader([]byte("12345678"))); err == nil {
		t.Fatal("Generate with a short reader returned nil error")
	}
}

// An unconfigured peeq (empty stored hash) must not authenticate anything,
// including a request that presents the empty string.
func TestVerify(t *testing.T) {
	token, err := Generate(bytes.NewReader(bytes.Repeat([]byte{0x07}, 32)))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	hash := Hash(token)
	if !Verify(token, hash) {
		t.Fatalf("Verify rejected the token that produced the hash")
	}
	for _, c := range []struct{ token, hash string }{
		{token + "x", hash},
		{"peeq_totally-different-value-that-is-wrong", hash},
		{"", ""},
		{"peeq_anything", ""},
	} {
		if Verify(c.token, c.hash) {
			t.Fatalf("Verify(%q, %q) accepted", c.token, c.hash)
		}
	}
}

// Known-answer test: pins algorithm (SHA-256), encoding (hex), lowercasing.
func TestHash_knownAnswer(t *testing.T) {
	const want = "8f1e7ed590311056659024d557dfa37f5d9a55a12196c63cdabb0b5bb780c072"
	if got := Hash("peeq_abc"); got != want {
		t.Fatalf("Hash = %q, want %q", got, want)
	}
}
