package tokenauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/trick77/peeq/internal/apitoken"
	"github.com/trick77/ship/kit/auth"
)

// fakeTokens is a TokenHashLookup returning a fixed hash.
type fakeTokens struct{ hash string }

func (f fakeTokens) APITokenHash(context.Context) string { return f.hash }

// okHandler records that the protected handler was reached.
func okHandler(reached *bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*reached = true
		w.WriteHeader(http.StatusOK)
	})
}

func TestRequireToken(t *testing.T) {
	const token = "peeq_valid-token-value"
	stored := fakeTokens{hash: apitoken.Hash(token)}
	cases := []struct {
		name   string
		header string
		lookup TokenHashLookup
		want   int
	}{
		{"valid", "Bearer " + token, stored, http.StatusOK},
		{"lowercase scheme", "bearer " + token, stored, http.StatusOK},
		{"wrong token", "Bearer peeq_wrong-token-value", stored, http.StatusUnauthorized},
		{"missing header", "", stored, http.StatusUnauthorized},
		{"empty bearer value", "Bearer ", stored, http.StatusUnauthorized},
		{"wrong scheme", "Basic " + token, stored, http.StatusUnauthorized},
		{"no token configured", "Bearer " + token, fakeTokens{}, http.StatusUnauthorized},
		{"nil lookup", "Bearer " + token, nil, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			req := httptest.NewRequest(http.MethodPut, "/api/machine/cookie", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			NewTokenMiddleware(tc.lookup).RequireToken(okHandler(&reached)).ServeHTTP(rec, req)
			if rec.Code != tc.want || reached != (tc.want == http.StatusOK) {
				t.Fatalf("status = %d reached = %v, want %d", rec.Code, reached, tc.want)
			}
		})
	}
}

// A token request is not a session: handlers behind RequireToken must not be
// able to assume auth.FromContext works.
func TestRequireToken_doesNotPutAUserInTheContext(t *testing.T) {
	const token = "peeq_valid-token-value"
	var sawUser bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawUser = auth.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPut, "/api/machine/cookie", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	NewTokenMiddleware(fakeTokens{hash: apitoken.Hash(token)}).RequireToken(h).ServeHTTP(httptest.NewRecorder(), req)
	if sawUser {
		t.Fatalf("a user was present in the context of a token request")
	}
}
