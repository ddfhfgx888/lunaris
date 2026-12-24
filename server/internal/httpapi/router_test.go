package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthAndBootstrap(t *testing.T) {
	h := NewRouter(Deps{Version: "test"})
	for path, want := range map[string]string{
		"/api/v1/health":    `"status":"ok"`,
		"/api/v1/bootstrap": `"modelsConfigured":false`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}
