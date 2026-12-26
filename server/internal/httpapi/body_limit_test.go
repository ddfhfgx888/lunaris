package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

// countingZeros 源源不断地给出字节，并记下被读走了多少。
type countingZeros struct{ read, max int64 }

func (z *countingZeros) Read(p []byte) (int, error) {
	if z.read >= z.max {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'a'
	}
	z.read += int64(len(p))
	return len(p), nil
}

// 未登录的访客接口：超大请求体读到上限就拒绝，不会整个读进内存。
func TestGuestOversizedBodyRejected(t *testing.T) {
	e, _, _ := m5Setup(t)
	// Isolate request-size handling from the configurable AI handoff threshold.
	cfg := e.s.supportCfg(t.Context())
	cfg.AIRepliesBeforeHuman = 0
	if err := e.s.saveSetting(t.Context(), "support", cfg); err != nil {
		t.Fatal(err)
	}
	_, b := e.call("POST", api5+"/support/guest/tickets", "", map[string]any{"message": "hello"})
	v := jsonOf[struct {
		Ticket     struct{ ID string }
		GuestToken string
	}](b)
	if v.Ticket.ID == "" {
		t.Fatalf("建工单: %s", b)
	}
	base := api5 + "/support/guest/tickets"
	for path, field := range map[string]string{base: "message", base + "/" + v.Ticket.ID + "/messages": "content", base + "/" + v.Ticket.ID + "/escalate": "reason"} {
		z := &countingZeros{max: 200 << 20}
		req, _ := http.NewRequest("POST", e.srv.URL+path, io.MultiReader(strings.NewReader(`{"`+field+`":"`), z, strings.NewReader(`"}`)))
		req.Header.Set("X-Guest-Token", v.GuestToken)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s: 状态 %d，应为 400", path, resp.StatusCode)
			}
		}
		if z.read > 16<<20 { // 套接字缓冲之外不应再读
			t.Errorf("%s: 服务端读了 %d MB", path, z.read>>20)
		}
	}
	// 不带请求体仍可转人工
	req, _ := http.NewRequest("POST", e.srv.URL+base+"/"+v.Ticket.ID+"/escalate", nil)
	req.Header.Set("X-Guest-Token", v.GuestToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("空请求体转人工: %d", resp.StatusCode)
	}
}

// 读请求体的函数都必须先设上限（MaxBytesReader 或 LimitReader），新接口漏了会在这里失败。
func TestEveryRequestBodyHasALimit(t *testing.T) {
	files, _ := os.ReadDir(".")
	fset := token.NewFileSet()
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(fset, f.Name(), src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range parsed.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			text := string(src[fset.Position(fn.Pos()).Offset:fset.Position(fn.End()).Offset])
			reads := false
			for _, s := range []string{"NewDecoder(r.Body)", "ReadAll(r.Body)", "r.FormFile(", "r.ParseMultipartForm(", "r.ParseForm("} {
				reads = reads || strings.Contains(text, s)
			}
			if reads && !strings.Contains(text, "http.MaxBytesReader(w, r.Body") {
				t.Errorf("%s: %s 读取请求体前没有设置大小上限", f.Name(), fn.Name.Name)
			}
		}
	}
}
