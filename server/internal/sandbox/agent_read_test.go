package sandbox

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// readRT 实现 FileReader：模拟二进制安全的整文件读取。
type readRT struct {
	data map[string][]byte
}

func (r *readRT) Ensure(context.Context, Spec) error { return nil }
func (r *readRT) Exec(context.Context, string, string, time.Duration, []byte) (ExecResult, error) {
	return ExecResult{Stdout: "exec-path"}, nil
}
func (r *readRT) Stop(context.Context, string) error           { return nil }
func (r *readRT) Remove(context.Context, string, string) error { return nil }
func (r *readRT) Count(context.Context) (int, error)           { return 0, nil }
func (r *readRT) ReadFile(_ context.Context, _ string, p string, max int) ([]byte, bool, error) {
	b, ok := r.data[p]
	if !ok {
		return nil, false, errNotFound
	}
	if len(b) > max {
		return b[:max], true, nil
	}
	return b, false, nil
}

var errNotFound = &notFound{}

type notFound struct{}

func (*notFound) Error() string { return "cat: No such file or directory" }

func TestAgentReadFileBinarySafe(t *testing.T) {
	big := bytes.Repeat([]byte{0x00, 0xff, 0x10}, 200<<10) // 600KB，远超 Exec 的 64KB 输出上限
	rt := &readRT{data: map[string][]byte{"/workspace/a.bin": big, "/workspace/huge": make([]byte, MaxFileRead+1)}}
	srv := httptest.NewServer(NewAgentHandler(rt, "tok-1234567890"))
	defer srv.Close()
	c := NewClient(srv.URL, "tok-1234567890")
	ctx := context.Background()
	id := "11111111-1111-4111-8111-111111111111"
	got, err := c.ReadFile(ctx, id, "a.bin")
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("应完整读回二进制: %d/%d %v", len(got), len(big), err)
	}
	if _, err := c.ReadFile(ctx, id, "huge"); err == nil || !strings.Contains(err.Error(), "MB") {
		t.Fatalf("超过上限应报错而不是截断: %v", err)
	}
	if _, err := c.ReadFile(ctx, id, "nope"); err == nil {
		t.Fatal("不存在的文件应报错")
	}
	if _, err := c.ReadFile(ctx, id, "../etc/passwd"); err == nil {
		t.Fatal("逃出 /workspace 应被拒绝")
	}
}
