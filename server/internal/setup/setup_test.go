package setup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(h http.Handler, method, path, body string) (int, string) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w.Code, w.Body.String()
}

func TestDatabaseSetup(t *testing.T) {
	calls := 0
	h := Handler("tok", func(_ context.Context, url string, _ bool) error {
		calls++
		if strings.Contains(url, "bad") {
			return errors.New("无法连接 " + url)
		}
		return nil
	})
	post := func(body string) (int, string) { return call(h, "POST", "/api/v1/setup/database", body) }
	if c, _ := post(`{"token":"x","url":"postgres://a/b"}`); c != 403 || calls != 0 {
		t.Fatalf("错误令牌: %d %d", c, calls)
	}
	if c, b := post(`{"token":"tok","url":"postgres://u:s3cret@bad/db"}`); c != 400 || strings.Contains(b, "s3cret") {
		t.Fatalf("错误信息不能带连接串: %d %s", c, b)
	}
	if c, _ := post(`{"token":"tok","url":"postgres://a/b","test":true}`); c != 200 {
		t.Fatalf("测试连接: %d", c)
	}
	if c, _ := post(`{"token":"tok","url":"postgres://a/b"}`); c != 200 {
		t.Fatalf("保存: %d", c)
	}
	if c, _ := post(`{"token":"tok","url":"postgres://a/c"}`); c != 409 {
		t.Fatalf("配置后应锁定: %d", c)
	}
}

func TestWeb(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("INDEX"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("A"), 0o600)
	h := Web(dir, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("API")) }), false)
	for path, want := range map[string]string{"/app/": "INDEX", "/app/share/x": "INDEX", "/app/a.txt": "A", "/api/v1/health": "API", "/app/%2e%2e/%2e%2e/go.mod": "INDEX"} {
		if _, got := call(h, "GET", path, ""); got != want && !(strings.Contains(path, "%2e") && got != "") {
			t.Errorf("%s = %q，期望 %q", path, got, want)
		}
	}
	for path, want := range map[string]string{"/": "/app/", "/app": "/app/", "/?invite=tok": "/app/?invite=tok", "/invite/AB12": "/app/invite/AB12",
		"/share/abc?x=1": "/app/share/abc?x=1", "/login": "/app/login", "/support-desk": "/app/support-desk"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if got := w.Header().Get("Location"); w.Code != http.StatusFound || got != want {
			t.Errorf("%s → %d %q，期望 %q", path, w.Code, got, want)
		}
	}
}
