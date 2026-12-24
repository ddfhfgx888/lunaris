package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 测试程序自己充当 docker：带 timeout 的执行会一直等，其余的把参数记下来。
func init() {
	log := os.Getenv("LUNARIS_FAKE_DOCKER")
	if log == "" {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(strings.ReplaceAll(args, "\n", " ") + "\n")
	_ = f.Close()
	if strings.Contains(args, " timeout ") {
		time.Sleep(20 * time.Second)
	}
	os.Exit(0)
}

// 点停止后，容器里的命令也要结束，而不只是断开连接。
func TestExecCancelKillsCommand(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("LUNARIS_FAKE_DOCKER", log)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(time.Second, cancel)
	d := &Docker{Bin: exe}
	if _, err := d.Exec(ctx, "11111111-1111-4111-8111-111111111111", "sleep 40", time.Minute, nil); err == nil {
		t.Fatal("取消后应返回错误")
	}
	b, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("应有执行和结束两次调用：%q", lines)
	}
	mark := strings.Fields(lines[0])[2]
	if !strings.HasPrefix(mark, execMark+"=") || !strings.HasSuffix(lines[1], " "+mark) || !strings.Contains(lines[1], "kill -9") {
		t.Fatalf("应按标记结束同一次执行：%q", lines)
	}
}
