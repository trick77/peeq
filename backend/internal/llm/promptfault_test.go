package llm

import (
	"context"
	"net/http"
	"testing"

	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

func TestIsPromptFault(t *testing.T) {
	for name, tc := range map[string]struct {
		arrange func(*llmwiretest.Server)
		want    bool
	}{
		"bad request": {func(s *llmwiretest.Server) { s.SetError(http.StatusBadRequest, "unsafe content") }, true},
		"auth":        {func(s *llmwiretest.Server) { s.SetError(http.StatusUnauthorized, "expired") }, false},
		"no credit":   {func(s *llmwiretest.Server) { s.SetError(http.StatusPaymentRequired, "top up") }, false},
		"rate limit":  {func(s *llmwiretest.Server) { s.SetError(http.StatusTooManyRequests, "slow") }, false},
		"upstream":    {func(s *llmwiretest.Server) { s.SetError(http.StatusBadGateway, "down") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			c, srv := fakeClient(t, Config{})
			tc.arrange(srv)
			_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
			if err == nil {
				t.Fatal("no error")
			}
			if got := IsPromptFault(err); got != tc.want {
				t.Errorf("IsPromptFault(%v) = %v, want %v", err, got, tc.want)
			}
		})
	}
}
