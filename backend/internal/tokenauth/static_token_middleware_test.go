package tokenauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// An empty configured secret must never match an empty or absent credential.
func TestStaticToken(t *testing.T) {
	cases := []struct {
		name, secret, header string
		want                 int
	}{
		{"configured secret", "s3cret-value", "Bearer s3cret-value", http.StatusOK},
		{"missing", "s3cret-value", "", http.StatusUnauthorized},
		{"wrong secret", "s3cret-value", "Bearer nope", http.StatusUnauthorized},
		{"prefix only", "s3cret-value", "Bearer s3cret", http.StatusUnauthorized},
		{"wrong scheme", "s3cret-value", "Token s3cret-value", http.StatusUnauthorized},
		{"empty secret", "", "Bearer ", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			NewStaticTokenMiddleware(tc.secret).RequireToken(okHandler(&reached)).ServeHTTP(rec, req)
			if rec.Code != tc.want || reached != (tc.want == http.StatusOK) {
				t.Fatalf("status = %d reached = %v, want %d", rec.Code, reached, tc.want)
			}
			if tc.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want Bearer", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}
