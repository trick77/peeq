package rag

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

func TestEmbedReturnsVectorsInInputOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float32{0.2, 0.2}},
				{"index": 0, "embedding": []float32{0.1, 0.1}},
			},
		})
	}))
	defer srv.Close()
	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL}, srv.Client())
	vecs, err := c.Embed(context.Background(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 2 || vecs[0][0] != 0.1 || vecs[1][0] != 0.2 {
		t.Fatalf("vectors misaligned: %v", vecs)
	}
}

// EmbedBatched exists because chapter chunks roughly doubled how many texts one
// video contributes, and the whole set used to ride in a single request under a
// one-minute timeout.
func TestEmbedBatchedSplitsAndPreservesOrder(t *testing.T) {
	var requests int
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		requests++
		sizes = append(sizes, len(req.Input))
		// Encode each input's index into its vector so order can be checked.
		data := make([]map[string]any, 0, len(req.Input))
		for i, in := range req.Input {
			n, _ := strconv.Atoi(strings.TrimPrefix(in, "t"))
			data = append(data, map[string]any{"index": i, "embedding": []float32{float32(n)}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL}, srv.Client())
	inputs := make([]string, 150)
	for i := range inputs {
		inputs[i] = "t" + strconv.Itoa(i)
	}
	vecs, err := c.EmbedBatched(context.Background(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != len(inputs) {
		t.Fatalf("got %d vectors for %d inputs", len(vecs), len(inputs))
	}
	if requests != 3 {
		t.Errorf("requests = %d (sizes %v), want 3 for 150 inputs at 64 per batch", requests, sizes)
	}
	// Order across batch boundaries is what a chunk-to-vector mapping depends on.
	for i, v := range vecs {
		if int(v[0]) != i {
			t.Fatalf("vector %d carries value %v — order was not preserved", i, v[0])
		}
	}
}

// A partial vector set cannot be stored (ReplaceVideoChunks needs one vector
// per row), so any failing batch must fail the whole call.
func TestEmbedBatchedFailsWholeCallOnBatchError(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, 0, len(req.Input))
		for i := range req.Input {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL}, srv.Client())
	inputs := make([]string, 130)
	for i := range inputs {
		inputs[i] = "t"
	}
	if _, err := c.EmbedBatched(context.Background(), inputs); err == nil {
		t.Fatal("a failing batch must fail the whole call")
	}
}

// The model is configuration; its width is its llmwire profile's. Both are
// what the worker's IndexMeta and the boot width check read.
func TestEmbedClient_modelAndWidthComeFromConfigAndProfile(t *testing.T) {
	c := mustEmbedClient(t, EmbedConfig{BaseURL: "http://example.invalid"}, nil)
	if c.Model() != llmwiretest.EmbedModel {
		t.Errorf("Model() = %q, want the configured %q", c.Model(), llmwiretest.EmbedModel)
	}
	if c.Dim() != llmwiretest.EmbedDimensions {
		t.Errorf("Dim() = %d, want the profile's %d", c.Dim(), llmwiretest.EmbedDimensions)
	}
}

// A missing, unknown or non-embeddings model is refused at construction, named
// by its env var, with the choices that would work.
func TestNewEmbedClient_refusesAModelThatIsNotAnEmbeddingModel(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		want        []string
	}{
		{"missing", "", []string{"BACKEND_EMBED_MODEL", "required", llmwiretest.EmbedModel}},
		{"unknown", "no-such-model", []string{"BACKEND_EMBED_MODEL", "no-such-model"}},
		{"chat model", llmwiretest.ChatModel, []string{"BACKEND_EMBED_MODEL", "not embeddings", llmwiretest.EmbedModel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewEmbedClient(EmbedConfig{Model: tc.model, Registry: llmwiretest.Registry(),
				BaseURL: "http://example.invalid"}, nil)
			if err == nil {
				t.Fatal("NewEmbedClient accepted it")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to mention %q", err, w)
				}
			}
		})
	}
}

func TestCheckVecWidth(t *testing.T) {
	if err := CheckVecWidth(8, "m", 8); err != nil {
		t.Fatalf("matching widths refused: %v", err)
	}
	err := CheckVecWidth(1536, "m", 8)
	if err == nil {
		t.Fatal("a width mismatch must refuse boot")
	}
	for _, w := range []string{"1536", "8", "m", "BACKEND_EMBED_MODEL", "re-index", "embed_rev"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err = %q, want it to mention %q", err, w)
		}
	}
}

// mustEmbedClient is NewEmbedClient for a test whose EmbedConfig names its
// fake server, so the only way it can fail is a bug in the constructor.
func mustEmbedClient(t testing.TB, cfg EmbedConfig, hc *http.Client) *EmbedClient {
	t.Helper()
	if cfg.Model == "" {
		cfg.Model = llmwiretest.EmbedModel
	}
	if cfg.Registry == nil {
		cfg.Registry = llmwiretest.Registry()
	}
	c, err := NewEmbedClient(cfg, hc)
	if err != nil {
		t.Fatalf("NewEmbedClient: %v", err)
	}
	return c
}

// Same contract as the chat client: the phrasing is this package's, the chain
// is llmwire's, so a caller can still classify the failure by errors.Is.
func TestEmbed_statusErrorsKeepLlmwiresChain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer srv.Close()
	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL}, srv.Client())
	_, err := c.Embed(context.Background(), []string{"a"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := err.Error(); got != "embedding failed with status 429: slow down" {
		t.Errorf("err = %q, the phrasing changed", got)
	}
	if !errors.Is(err, llmwire.ErrRateLimited) {
		t.Errorf("errors.Is(err, ErrRateLimited) = false; the chain to llmwire is cut")
	}
}
