package sandbox

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProc 用一个 Go 函数模拟沙箱里的进程（测试用）。
type fakeProc struct {
	inR, outR, errR *io.PipeReader
	inW, outW, errW *io.PipeWriter
	done            chan struct{}
	code            int
	killed          chan struct{}
	once            sync.Once
	sigs            []string
	mu              sync.Mutex
}

func (p *fakeProc) Stdin() io.WriteCloser { return p.inW }
func (p *fakeProc) Stdout() io.Reader     { return p.outR }
func (p *fakeProc) Stderr() io.Reader     { return p.errR }
func (p *fakeProc) Signal(sig string) error {
	p.mu.Lock()
	p.sigs = append(p.sigs, sig)
	p.mu.Unlock()
	if sig == "TERM" || sig == "KILL" {
		p.once.Do(func() { close(p.killed); _ = p.inR.CloseWithError(io.EOF) })
	}
	return nil
}
func (p *fakeProc) Wait() int { <-p.done; return p.code }

type fakeProcRT struct {
	fakeBase
	run   func(spec ProcSpec, stdin io.Reader, stdout, stderr io.Writer, killed <-chan struct{}) int
	specs []ProcSpec
	procs []*fakeProc
	mu    sync.Mutex
}

type fakeBase struct{}

func (fakeBase) Ensure(context.Context, Spec) error { return nil }
func (fakeBase) Exec(context.Context, string, string, time.Duration, []byte) (ExecResult, error) {
	return ExecResult{}, nil
}
func (fakeBase) Stop(context.Context, string) error           { return nil }
func (fakeBase) Remove(context.Context, string, string) error { return nil }
func (fakeBase) Count(context.Context) (int, error)           { return 0, nil }

func (f *fakeProcRT) StartProc(_ context.Context, _ string, spec ProcSpec) (Proc, error) {
	p := &fakeProc{done: make(chan struct{}), killed: make(chan struct{})}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	p.errR, p.errW = io.Pipe()
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.procs = append(f.procs, p)
	f.mu.Unlock()
	go func() {
		p.code = f.run(spec, p.inR, p.outW, p.errW, p.killed)
		p.outW.Close()
		p.errW.Close()
		close(p.done)
	}()
	return p, nil
}

const sid = "11111111-1111-4111-8111-111111111111"

func TestProcSessionStream(t *testing.T) {
	rt := &fakeProcRT{run: func(spec ProcSpec, stdin io.Reader, stdout, stderr io.Writer, killed <-chan struct{}) int {
		io.WriteString(stderr, "booting\n")
		io.WriteString(stdout, "env="+spec.Env["LUNARIS_GATEWAY_URL"]+" dir="+spec.Dir+"\n")
		sc := bufio.NewScanner(stdin)
		for sc.Scan() {
			l := sc.Text()
			if l == "quit" {
				return 7
			}
			io.WriteString(stdout, "echo:"+l+" still-same-line\n") // U+2028 不是分隔符
		}
		return 143
	}}
	srv := httptest.NewServer(NewAgentHandlerWith(rt, "tok-1234567890abcdef", AgentOptions{GatewayURL: "http://10.88.0.1:7071"}))
	defer srv.Close()
	c := NewClient(srv.URL, "tok-1234567890abcdef")
	ctx := context.Background()

	if _, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"pi"}, Dir: "/etc"}); err == nil {
		t.Fatal("工作目录必须在 /workspace 内")
	}
	if _, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"pi"}, Env: map[string]string{"BAD-KEY": "x"}}); err == nil {
		t.Fatal("非法环境变量名应被拒绝")
	}
	pid, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"pi", "--mode", "rpc"}, Dir: "proj", Gateway: true, Env: map[string]string{"A": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := rt.specs[0]; s.Dir != "/workspace/proj" || s.Env["A"] != "1" || s.MaxSec != 3600 {
		t.Fatalf("spec 规范化不对: %+v", s)
	}
	var evs []ProcEvent
	var mu sync.Mutex
	done := make(chan error, 1)
	go func() {
		done <- c.ProcStream(ctx, sid, pid, func(e ProcEvent) { mu.Lock(); evs = append(evs, e); mu.Unlock() })
	}()
	// 同一进程只能有一个读取方
	time.Sleep(50 * time.Millisecond)
	if err := c.ProcStream(ctx, sid, pid, func(ProcEvent) {}); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("第二个读取方应 409: %v", err)
	}
	if err := c.WriteStdin(ctx, sid, pid, []byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteStdin(ctx, sid, pid, []byte("quit\n")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var outs, errs []string
	var code *int
	for _, e := range evs {
		switch e.T {
		case "out":
			outs = append(outs, e.Line)
		case "err":
			errs = append(errs, e.Line)
		case "exit":
			code = e.Code
		}
	}
	if len(outs) != 2 || outs[0] != "env=http://10.88.0.1:7071 dir=/workspace/proj" || outs[1] != "echo:hello still-same-line" {
		t.Fatalf("stdout 行不对: %q", outs)
	}
	if len(errs) != 1 || errs[0] != "booting" || code == nil || *code != 7 {
		t.Fatalf("stderr / 退出码不对: %q %v", errs, code)
	}
}

func TestProcSessionCloseAndLimits(t *testing.T) {
	rt := &fakeProcRT{run: func(_ ProcSpec, stdin io.Reader, _, _ io.Writer, killed <-chan struct{}) int {
		<-killed
		return 143
	}}
	srv := httptest.NewServer(NewAgentHandler(rt, "tok-1234567890abcdef"))
	defer srv.Close()
	c := NewClient(srv.URL, "tok-1234567890abcdef")
	ctx := context.Background()
	if _, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"x"}, Gateway: true}); err == nil {
		t.Fatal("节点没配置转发时 gateway=true 应失败")
	}
	var pids []string
	for i := 0; i < 4; i++ {
		pid, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"x"}})
		if err != nil {
			t.Fatal(err)
		}
		pids = append(pids, pid)
	}
	if _, err := c.StartProc(ctx, sid, ProcSpec{Cmd: []string{"x"}}); err == nil {
		t.Fatal("每个沙箱最多 4 个会话进程")
	}
	if err := c.SignalProc(ctx, sid, pids[0], "HUP"); err == nil {
		t.Fatal("不支持的信号应失败")
	}
	if err := c.CloseProc(ctx, sid, pids[0]); err != nil {
		t.Fatal(err)
	}
	if sigs := rt.procs[0].sigs; len(sigs) == 0 || sigs[0] != "TERM" {
		t.Fatalf("关闭应先发 TERM: %v", sigs)
	}
	var code int
	_ = c.ProcStream(ctx, sid, pids[0], func(e ProcEvent) {
		if e.T == "exit" {
			code = *e.Code
		}
	})
	if code != 143 {
		t.Fatalf("关闭后应读到退出事件: %d", code)
	}
	// 停止沙箱：其余会话进程全部结束
	if err := c.Stop(ctx, sid); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 4; i++ {
		select {
		case <-rt.procs[i].done:
		case <-time.After(2 * time.Second):
			t.Fatalf("停止沙箱后进程 %d 应结束", i)
		}
	}
	if err := c.WriteStdin(ctx, sid, "nope", []byte("x")); err == nil {
		t.Fatal("不存在的进程应 404")
	}
	if err := c.WriteStdin(ctx, "22222222-2222-4222-8222-222222222222", pids[1], []byte("x")); err == nil {
		t.Fatal("别的沙箱不能访问该进程")
	}
}

func TestGatewayProxy(t *testing.T) {
	var got []string
	var mu sync.Mutex
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization")+" cookie="+r.Header.Get("Cookie"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: ok\n\n")
	}))
	defer up.Close()
	h, err := NewGatewayProxy(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(h)
	defer gw.Close()
	do := func(method, path, auth string) int {
		req, _ := http.NewRequest(method, gw.URL+path, strings.NewReader(`{}`))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("Cookie", "secret=1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := do("POST", "/v1/chat/completions", "Bearer lxa-abc"); c != 200 {
		t.Fatalf("代理令牌应放行: %d", c)
	}
	if c := do("GET", "/v1/models", "Bearer lxa-abc"); c != 200 {
		t.Fatalf("/v1/models 应放行: %d", c)
	}
	for _, bad := range []struct{ m, p, a string }{
		{"POST", "/v1/chat/completions", "Bearer lx-personal"},
		{"POST", "/v1/chat/completions", ""},
		{"GET", "/api/v1/me", "Bearer lxa-abc"},
		{"POST", "/v1/embeddings", "Bearer lxa-abc"},
		{"GET", "/v1/chat/completions", "Bearer lxa-abc"},
	} {
		if c := do(bad.m, bad.p, bad.a); c == 200 {
			t.Fatalf("%v 不应被转发", bad)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || !strings.Contains(got[0], "auth=Bearer lxa-abc") || !strings.HasSuffix(got[0], "cookie=") {
		t.Fatalf("只应转发两次且不带多余请求头: %q", got)
	}
}
