package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/config"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/toolkit/llmwire"
)

// The hosts are llmwire's profiles' and the keys are llmwire's to read from
// the environment; what main owns is handing each client its configured model
// and refusing to boot, with the variable named, when a key or model is
// missing. The models come from llmwire's default registry; any chat model
// that can fill the chat role and any embeddings model would do.
func TestNewModelClients_namesTheMissingVariable(t *testing.T) {
	if _, _, _, err := newModelClients(config.Config{}); err == nil || !strings.Contains(err.Error(), "BACKEND_EMBED_MODEL") {
		t.Fatalf("unset model: got %v, want the unset embedding model named", err)
	}

	reg := llmwire.Default()
	chat := reg.ChatModels(llm.ChatNeeds)
	if len(chat) == 0 {
		t.Fatal("llmwire ships no chat model that can fill the chat role")
	}
	var embed string
	for _, id := range reg.Models() {
		if _, err := reg.LookupEmbedding(id); err == nil {
			embed = id
			break
		}
	}
	if embed == "" {
		t.Fatal("llmwire ships no embeddings model")
	}
	cfg := config.Config{ChatModel: chat[0], EmbedModel: embed}
	vars := map[string]bool{}
	setKey := func(id string) {
		p, err := reg.Lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		v := "LLMWIRE_" + strings.ToUpper(p.Provider) + "_API_KEY"
		vars[v] = true
		t.Setenv(v, "x")
	}
	setKey(cfg.ChatModel)
	setKey(cfg.EmbedModel)
	// Unset, unknown, or a chat model: nothing would classify, so no boot.
	for _, id := range []string{"", "no-such-model", chat[0]} {
		cfg.DecisionModel = id
		if _, _, _, err := newModelClients(cfg); err == nil || !strings.Contains(err.Error(), "BACKEND_DECISION_MODEL") ||
			!strings.Contains(err.Error(), reg.DecisionModels()[0]) {
			t.Fatalf("decision model %q: got %v, want the variable and the choices named", id, err)
		}
	}
	for _, id := range reg.Models() {
		// A model behind a gateway needs that gateway's host too.
		if p, _ := reg.Lookup(id); p.Endpoint == llmwire.EndpointDecisions && p.Gateway == "" {
			cfg.DecisionModel = id
			break
		}
	}
	setKey(cfg.DecisionModel)
	if _, _, _, err := newModelClients(cfg); err != nil {
		t.Fatalf("all keys set: %v", err)
	}
	for v := range vars {
		t.Run(v, func(t *testing.T) {
			t.Setenv(v, "")
			_, _, _, err := newModelClients(cfg)
			var me *llmwire.MissingEnvError
			if !errors.As(err, &me) || !strings.Contains(err.Error(), v) {
				t.Fatalf("got %v, want a MissingEnvError naming %s", err, v)
			}
		})
	}
}

// The resolver runs on every yt-dlp invocation and reflects YtdlpDir now: PATH
// fallback until an EXECUTABLE install appears (a half-written download is not
// one), then that path, with no restart and no value cached at boot.
func TestResolveYtdlpBin_picksUpNewlyAppearedBinary(t *testing.T) {
	dir := t.TempDir()
	if got := resolveYtdlpBin(dir); got != "yt-dlp" {
		t.Fatalf("resolveYtdlpBin(empty dir) = %q, want %q (PATH fallback)", got, "yt-dlp")
	}
	binPath := ytdlp.InstalledBin(dir)
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write non-exec binary: %v", err)
	}
	if got := resolveYtdlpBin(dir); got != "yt-dlp" {
		t.Fatalf("resolveYtdlpBin(non-exec) = %q, want PATH fallback %q", got, "yt-dlp")
	}
	if err := os.Chmod(binPath, 0o755); err != nil {
		t.Fatalf("chmod binary: %v", err)
	}
	want, err := filepath.EvalSymlinks(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolveYtdlpBin(dir); got != want {
		t.Fatalf("resolveYtdlpBin(installed) = %q, want %q", got, want)
	}
}

// The install is a link to a release tree, and the resolver must name the tree
// itself, so a link swapped while yt-dlp starts cannot hand the run another
// release.
func TestResolveYtdlpBin_returnsTheReleaseTree(t *testing.T) {
	dir := t.TempDir()
	rel, err := filepath.Rel(dir, ytdlp.InstalledBin(dir))
	if err != nil {
		t.Fatal(err)
	}
	top := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
	if top == rel {
		t.Skip("this platform installs a single binary, not a tree")
	}
	inTree := filepath.Join(dir, ".tree-a", strings.TrimPrefix(filepath.ToSlash(rel), top+"/"))
	if err := os.MkdirAll(filepath.Dir(inTree), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inTree, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".tree-a", filepath.Join(dir, top)); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(inTree)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolveYtdlpBin(dir); got != want {
		t.Fatalf("resolveYtdlpBin = %q, want the tree path %q", got, want)
	}
}

// The process logger is kit's behind peeq's redactor: an error's URL loses
// its query string (the OIDC callback's live code), and an unknown level
// refuses to boot.
func TestSetupLogging(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var buf bytes.Buffer
	if err := setupLogging(&buf, "debug"); err != nil {
		t.Fatal(err)
	}
	slog.Debug("fetch failed", logging.Err(errors.New(`Get "https://h/cb?code=SECRET": refused`)))
	if out := buf.String(); strings.Contains(out, "SECRET") || !strings.Contains(out, "https://h/cb") {
		t.Fatalf("log = %q, want the URL without its query", out)
	}
	if m := ecsLine(t, buf.Bytes()); m["message"] != "fetch failed" || m["log.level"] != "debug" {
		t.Errorf("line = %v, want the debug message", m)
	}

	buf.Reset()
	slog.SetDefault(previous)
	err := setupLogging(&buf, "verbose")
	if err == nil || !strings.Contains(err.Error(), "BACKEND_LOG_LEVEL") {
		t.Fatalf("unknown level err = %v, want one naming BACKEND_LOG_LEVEL", err)
	}
	// The line main writes about it has the same shape as every other.
	slog.Error("fatal", logging.Err(err))
	if m := ecsLine(t, buf.Bytes()); !strings.Contains(m["error.message"].(string), "verbose") {
		t.Errorf("line = %v, want the refused level named", m)
	}
}

// ecsLine parses a single ECS line of the service.
func ecsLine(t *testing.T, line []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatalf("log line is not one JSON object: %q", line)
	}
	if m["service.name"] != "peeq" {
		t.Fatalf("service.name = %v, want peeq", m["service.name"])
	}
	return m
}
