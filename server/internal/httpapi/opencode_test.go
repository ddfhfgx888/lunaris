package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCodeLocalOnly(t *testing.T) {
	for _, tc := range []struct {
		env, engine string
		valid       bool
	}{
		{"local", "opencode", true}, {"cloud", "opencode", false}, {"cloud", "pi", true}, {"local", "unknown", false},
	} {
		out, msg := parseCodeInput(&codeInput{Environment: tc.env, Engine: tc.engine})
		if (msg == "") != tc.valid || tc.valid && (out == nil || out.Engine != tc.engine) {
			t.Fatalf("%+v: %v %s", tc, out, msg)
		}
	}
}

func TestNativeDownloadRoutes(t *testing.T) {
	dir := t.TempDir()
	handler := WithSite(Deps{}, dir, http.NotFoundHandler())
	for _, file := range []string{"install.sh", "install.ps1", "download/cli/lunaris-windows-amd64.exe", "download/cli/opencode-linux-arm64"} {
		p := filepath.Join(dir, "site", file)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("native"), 0644); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/"+file, nil)
		req.Header.Set("Range", "bytes=0-2")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 206 || w.Body.String() != "nat" {
			t.Fatalf("%s: %d %q", file, w.Code, w.Body.String())
		}
	}
}
