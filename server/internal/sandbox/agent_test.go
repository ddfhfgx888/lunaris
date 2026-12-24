package sandbox

import (
	"context"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 需要本机有 Docker，并设置 LUNARIS_TEST_DOCKER=1（会拉取并运行 alpine 容器）。
func TestAgentWithDocker(t *testing.T) {
	if testEnv("LUNARIS_TEST_DOCKER") != "1" {
		t.Skip("未设置 LUNARIS_TEST_DOCKER=1")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("没有 docker")
	}
	rt := &Docker{DefaultImage: "alpine:3.20", User: "0:0"}
	srv := httptest.NewServer(NewAgentHandler(rt, "test-token-1234567890"))
	defer srv.Close()
	ctx := context.Background()

	bad := NewClient(srv.URL, "wrong")
	if _, err := bad.Health(ctx); err == nil {
		t.Fatal("错误令牌应被拒绝")
	}
	c := NewClient(srv.URL, "test-token-1234567890")
	if _, err := c.Health(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}

	id, ws := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	t.Cleanup(func() { _ = c.Remove(ctx, id, ws) })
	if err := c.Ensure(ctx, Spec{ID: id, Workspace: ws, MemMB: 256}); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if err := c.Ensure(ctx, Spec{ID: id, Workspace: ws}); err != nil { // 幂等
		t.Fatalf("ensure 第二次: %v", err)
	}

	r, err := c.Exec(ctx, id, "echo hello && echo oops >&2 && pwd", 20)
	if err != nil || r.ExitCode != 0 || !strings.Contains(r.Stdout, "hello") || !strings.Contains(r.Stdout, "/workspace") || !strings.Contains(r.Stderr, "oops") {
		t.Fatalf("exec: %+v %v", r, err)
	}
	if r, _ = c.Exec(ctx, id, "exit 3", 20); r.ExitCode != 3 {
		t.Fatalf("退出码应为 3: %+v", r)
	}
	// 引号与特殊字符的路径
	if err := c.WriteFile(ctx, id, "dir with space/it's.txt", []byte("内容\n第二行")); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	b, err := c.ReadFile(ctx, id, "/workspace/dir with space/it's.txt")
	if err != nil || string(b) != "内容\n第二行" {
		t.Fatalf("读文件: %q %v", b, err)
	}
	if err := c.WriteFile(ctx, id, "/etc/passwd", []byte("x")); err == nil {
		t.Fatal("不应允许写 /workspace 之外")
	}
	if _, err := c.ReadFile(ctx, id, "../etc/passwd"); err == nil {
		t.Fatal("不应允许读 /workspace 之外")
	}
	// 无网络
	if r, _ = c.Exec(ctx, id, "wget -q -T 3 -O- http://1.1.1.1 >/dev/null 2>&1; echo $?", 20); strings.TrimSpace(r.Stdout) == "0" {
		t.Fatalf("默认不应有网络: %+v", r)
	}
	// 超时
	start := time.Now()
	r, _ = c.Exec(ctx, id, "sleep 30", 2)
	if !r.TimedOut || time.Since(start) > 15*time.Second {
		t.Fatalf("应超时终止: %+v (%v)", r, time.Since(start))
	}
	// 输出截断
	if r, _ = c.Exec(ctx, id, "head -c 200000 /dev/zero | tr '\\0' a", 20); len(r.Stdout) > maxOutput+100 || !strings.Contains(r.Stdout, "已截断") {
		t.Fatalf("输出应被截断: %d", len(r.Stdout))
	}
	// 休眠后唤醒，工作区文件仍在
	if err := c.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.Ensure(ctx, Spec{ID: id, Workspace: ws}); err != nil {
		t.Fatalf("唤醒: %v", err)
	}
	if b, err = c.ReadFile(ctx, id, "dir with space/it's.txt"); err != nil || !strings.Contains(string(b), "第二行") {
		t.Fatalf("休眠后文件丢失: %q %v", b, err)
	}
}
