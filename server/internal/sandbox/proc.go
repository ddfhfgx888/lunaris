package sandbox

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 会话进程（长连接进程流）：在沙箱里启动一个持续运行的进程（例如编码代理 Pi 的 RPC 模式），
// 后端可以随时向它的标准输入写数据、以行为单位流式读取标准输出 / 标准错误、发信号、关闭。
// 与一次性的 Exec 相互独立：Exec 适合短命令，会话进程适合需要双向流的长任务。
//
// Agent HTTP 接口（均需 Bearer 令牌）：
//
//	POST   /v1/sandboxes/{id}/procs                 {cmd:[...], env:{}, dir, maxSec, gateway} → {procId}
//	GET    /v1/sandboxes/{id}/procs/{pid}/stream    NDJSON：{"t":"out","line":…} / {"t":"err","line":…} / {"t":"exit","code":n}
//	POST   /v1/sandboxes/{id}/procs/{pid}/stdin     请求体原样写入标准输入
//	POST   /v1/sandboxes/{id}/procs/{pid}/signal    {signal:"INT"|"TERM"|"KILL"}
//	DELETE /v1/sandboxes/{id}/procs/{pid}           关闭：关标准输入 → TERM → 3 秒后 KILL
//
// 标准输出按 LF 分行（不按 U+2028 等 Unicode 换行切分，与 Pi RPC 的 JSONL 分帧一致），单行上限 8MB。

// ProcSpec 描述要启动的会话进程。
type ProcSpec struct {
	Cmd    []string          `json:"cmd"`
	Env    map[string]string `json:"env,omitempty"`
	Dir    string            `json:"dir,omitempty"`    // 工作目录，必须在 /workspace 内；空 = /workspace
	MaxSec int               `json:"maxSec,omitempty"` // 最长运行时间（秒），到点强制结束；0 = 默认 1 小时，最大 4 小时
	// Gateway 为 true 时注入 LUNARIS_GATEWAY_URL（容器内访问 Lunaris /v1 的转发地址，见 gateway.go）；节点没配置转发时启动失败。
	Gateway bool `json:"gateway,omitempty"`
}

// Proc 是一个运行中的会话进程。
type Proc interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	Signal(sig string) error // INT | TERM | KILL
	Wait() int               // 等进程结束，返回退出码
}

// ProcRuntime 是支持会话进程的运行时（Docker 实现；测试用假实现）。
type ProcRuntime interface {
	StartProc(ctx context.Context, id string, spec ProcSpec) (Proc, error)
}

// ProcEvent 是流式读取时的一行事件。
type ProcEvent struct {
	T    string `json:"t"` // out | err | exit
	Line string `json:"line,omitempty"`
	Code *int   `json:"code,omitempty"`
}

const (
	maxProcLine        = 8 << 20
	defaultProcMaxSec  = 3600
	maxProcMaxSec      = 4 * 3600
	maxProcsPerSandbox = 4
	maxProcsTotal      = 64
)

var (
	envKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	signalSet = map[string]bool{"INT": true, "TERM": true, "KILL": true}
)

func validateProcSpec(s *ProcSpec) error {
	if len(s.Cmd) == 0 || len(s.Cmd) > 64 || s.Cmd[0] == "" {
		return errors.New("cmd 不能为空，最多 64 个参数")
	}
	for _, a := range s.Cmd {
		if len(a) > 64<<10 || strings.ContainsRune(a, 0) {
			return errors.New("cmd 参数过长或含非法字符")
		}
	}
	if len(s.Env) > 64 {
		return errors.New("env 最多 64 项")
	}
	for k, v := range s.Env {
		if !envKeyRe.MatchString(k) || len(v) > 16<<10 || strings.ContainsRune(v, 0) {
			return fmt.Errorf("env %q 无效", k)
		}
	}
	dir := s.Dir
	if dir == "" {
		dir = workspace
	}
	p, err := cleanPath(dir)
	if err != nil {
		return err
	}
	s.Dir = p
	if s.MaxSec <= 0 {
		s.MaxSec = defaultProcMaxSec
	}
	s.MaxSec = min(s.MaxSec, maxProcMaxSec)
	return nil
}

// ---------- 进程管理（agent 内） ----------

type procEntry struct {
	id, sandbox string
	p           Proc
	events      chan ProcEvent
	mu          sync.Mutex
	wmu         sync.Mutex // 串行化标准输入写入，避免两次请求的行交错
	attached    bool
	closing     bool
	done        chan struct{}
	quit        chan struct{} // 关闭后不再等人读取剩余输出，名额得以释放
	quitOnce    sync.Once
	timer       *time.Timer
}

const procDrainGrace = time.Minute

// abandon：强制结束后再给读取方一点时间，之后丢弃没人读的输出。
func (e *procEntry) abandon(after time.Duration) {
	time.AfterFunc(after, func() { e.quitOnce.Do(func() { close(e.quit) }) })
}

func (e *procEntry) emit(ev ProcEvent) {
	select {
	case e.events <- ev:
	case <-e.quit:
	}
}

type procManager struct {
	mu       sync.Mutex
	procs    map[string]*procEntry
	starting map[string]int // 正在启动、还没登记的数量（按沙箱）
}

func newProcID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *procManager) start(ctx context.Context, rt ProcRuntime, sandboxID string, spec ProcSpec) (string, error) {
	m.mu.Lock()
	n, total := m.starting[sandboxID], len(m.procs)
	for _, e := range m.procs {
		if e.sandbox == sandboxID {
			n++
		}
	}
	for _, k := range m.starting {
		total += k
	}
	if n >= maxProcsPerSandbox || total >= maxProcsTotal {
		m.mu.Unlock()
		return "", errors.New("会话进程数已达上限")
	}
	if m.starting == nil { // 先占名额再启动，同时来的请求不会一起越过上限
		m.starting = map[string]int{}
	}
	m.starting[sandboxID]++
	m.mu.Unlock()
	release := func() { // 持有锁时调用
		if m.starting[sandboxID]--; m.starting[sandboxID] <= 0 {
			delete(m.starting, sandboxID)
		}
	}
	p, err := rt.StartProc(ctx, sandboxID, spec)
	if err != nil {
		m.mu.Lock()
		release()
		m.mu.Unlock()
		return "", err
	}
	e := &procEntry{id: newProcID(), sandbox: sandboxID, p: p, events: make(chan ProcEvent, 4096), done: make(chan struct{}), quit: make(chan struct{})}
	e.timer = time.AfterFunc(time.Duration(spec.MaxSec)*time.Second, func() { _ = p.Signal("KILL"); e.abandon(procDrainGrace) })
	m.mu.Lock()
	release()
	if m.procs == nil {
		m.procs = map[string]*procEntry{}
	}
	m.procs[e.id] = e
	m.mu.Unlock()
	var wg sync.WaitGroup
	read := func(r io.Reader, t string) {
		defer wg.Done()
		br := bufio.NewReaderSize(r, 64<<10)
		for {
			line, err := readLine(br)
			if line != "" || err == nil {
				e.emit(ProcEvent{T: t, Line: line})
			}
			if err != nil {
				_, _ = io.Copy(io.Discard, r)
				return
			}
		}
	}
	wg.Add(2)
	go read(p.Stdout(), "out")
	go read(p.Stderr(), "err")
	go func() {
		wg.Wait()
		code := p.Wait()
		close(e.done)
		e.timer.Stop()
		e.abandon(2 * time.Minute)
		e.emit(ProcEvent{T: "exit", Code: &code})
		close(e.events)
		// 退出后留一段时间让后端读完剩余事件，再从表里移除
		time.AfterFunc(2*time.Minute, func() { m.remove(e.id) })
	}()
	return e.id, nil
}

// readLine 读一行（不含结尾 LF / CRLF）；超长的行截断到 maxProcLine，其余丢弃。
func readLine(br *bufio.Reader) (string, error) {
	var sb strings.Builder
	for {
		chunk, err := br.ReadSlice('\n')
		if sb.Len() < maxProcLine {
			room := maxProcLine - sb.Len()
			if len(chunk) > room {
				chunk = chunk[:room]
			}
			sb.Write(chunk)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		s := strings.TrimSuffix(strings.TrimSuffix(sb.String(), "\n"), "\r")
		return s, err
	}
}

func (m *procManager) get(sandboxID, pid string) *procEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.procs[pid]; e != nil && e.sandbox == sandboxID {
		return e
	}
	return nil
}

func (m *procManager) remove(pid string) {
	m.mu.Lock()
	delete(m.procs, pid)
	m.mu.Unlock()
}

// close：关标准输入 → TERM → 3 秒后仍未退出则 KILL。
func (m *procManager) close(e *procEntry) {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return
	}
	e.closing = true
	e.mu.Unlock()
	_ = e.p.Stdin().Close()
	_ = e.p.Signal("TERM")
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
		_ = e.p.Signal("KILL")
	}
	e.abandon(procDrainGrace)
}

// killSandbox 结束某个沙箱的全部会话进程（沙箱停止 / 删除前调用）。
func (m *procManager) killSandbox(sandboxID string) {
	m.mu.Lock()
	var es []*procEntry
	for _, e := range m.procs {
		if e.sandbox == sandboxID {
			es = append(es, e)
		}
	}
	m.mu.Unlock()
	for _, e := range es {
		_ = e.p.Signal("KILL")
		e.abandon(procDrainGrace)
	}
}

func (m *procManager) routes(mux *http.ServeMux, rt Runtime, auth func(http.HandlerFunc) http.HandlerFunc, gatewayURL string) {
	prt, ok := rt.(ProcRuntime)
	mux.HandleFunc("POST /v1/sandboxes/{id}/procs", auth(func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			jerr(w, http.StatusNotImplemented, "该节点不支持会话进程")
			return
		}
		var s ProcSpec
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&s) != nil {
			jerr(w, http.StatusBadRequest, "请求无效")
			return
		}
		if err := validateProcSpec(&s); err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		if s.Gateway {
			if gatewayURL == "" {
				jerr(w, http.StatusBadRequest, "该节点没有配置到 Lunaris 的转发（LUNARIS_GATEWAY_*）")
				return
			}
			if s.Env == nil {
				s.Env = map[string]string{}
			}
			s.Env["LUNARIS_GATEWAY_URL"] = gatewayURL
		}
		pid, err := m.start(r.Context(), prt, r.PathValue("id"), s)
		if err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, map[string]any{"procId": pid})
	}))
	entry := func(w http.ResponseWriter, r *http.Request) *procEntry {
		e := m.get(r.PathValue("id"), r.PathValue("pid"))
		if e == nil {
			jerr(w, http.StatusNotFound, "会话进程不存在")
		}
		return e
	}
	mux.HandleFunc("GET /v1/sandboxes/{id}/procs/{pid}/stream", auth(func(w http.ResponseWriter, r *http.Request) {
		e := entry(w, r)
		if e == nil {
			return
		}
		e.mu.Lock()
		if e.attached {
			e.mu.Unlock()
			jerr(w, http.StatusConflict, "该会话进程已有读取方")
			return
		}
		e.attached = true
		e.mu.Unlock()
		defer func() { e.mu.Lock(); e.attached = false; e.mu.Unlock() }()
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		enc := json.NewEncoder(w)
		ping := time.NewTicker(15 * time.Second) // 空闲时发心跳行，避免中间设备断开连接
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ping.C:
				_ = enc.Encode(ProcEvent{T: "ping"})
			case ev, ok := <-e.events:
				if !ok {
					return
				}
				if enc.Encode(ev) != nil {
					return
				}
			}
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	mux.HandleFunc("POST /v1/sandboxes/{id}/procs/{pid}/stdin", auth(func(w http.ResponseWriter, r *http.Request) {
		e := entry(w, r)
		if e == nil {
			return
		}
		e.wmu.Lock()
		_, err := io.Copy(e.p.Stdin(), io.LimitReader(r.Body, 16<<20))
		e.wmu.Unlock()
		if err != nil {
			jerr(w, http.StatusGone, "写入标准输入失败："+err.Error())
			return
		}
		jok(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("POST /v1/sandboxes/{id}/procs/{pid}/signal", auth(func(w http.ResponseWriter, r *http.Request) {
		e := entry(w, r)
		if e == nil {
			return
		}
		var in struct{ Signal string }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in)
		if !signalSet[in.Signal] {
			jerr(w, http.StatusBadRequest, "signal 只能是 INT、TERM 或 KILL")
			return
		}
		if err := e.p.Signal(in.Signal); err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/procs/{pid}", auth(func(w http.ResponseWriter, r *http.Request) {
		e := entry(w, r)
		if e == nil {
			return
		}
		m.close(e)
		jok(w, map[string]any{"ok": true})
	}))
}

// ---------- Docker 实现 ----------

type dockerProc struct {
	d      *Docker
	cname  string
	pidRef string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
	stderr io.Reader
	once   sync.Once
	code   int
}

func (p *dockerProc) Stdin() io.WriteCloser { return p.stdin }
func (p *dockerProc) Stdout() io.Reader     { return p.stdout }
func (p *dockerProc) Stderr() io.Reader     { return p.stderr }

// Signal 在容器里给进程发信号（直接结束 docker exec 客户端并不会结束容器里的进程）。
func (p *dockerProc) Signal(sig string) error {
	if !signalSet[sig] {
		return errors.New("无效的信号")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, e, code, err := p.d.run(ctx, nil, "exec", p.cname, "sh", "-c", `kill -`+sig+` "$(cat `+p.pidRef+`)" 2>/dev/null; true`)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("发送信号失败：%s", strings.TrimSpace(e))
	}
	return nil
}

func (p *dockerProc) Wait() int {
	p.once.Do(func() {
		err := p.cmd.Wait()
		var ee *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			p.code = ee.ExitCode()
		default:
			p.code = -1
		}
	})
	return p.code
}

// StartProc 用 docker exec -i 在容器里启动进程：先把 shell 的 PID 写进 /tmp 下的文件再 exec 目标程序，Signal 据此发信号。
func (d *Docker) StartProc(_ context.Context, id string, spec ProcSpec) (Proc, error) {
	if !uuidRe.MatchString(id) {
		return nil, errors.New("无效的沙箱标识")
	}
	pidRef := "/tmp/.lxproc-" + newProcID()
	args := []string{"exec", "-i", "-w", spec.Dir}
	for k, v := range spec.Env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, cname(id), "sh", "-c", `echo $$ > `+pidRef+` && exec "$@"`, "sh")
	args = append(args, spec.Cmd...)
	cmd := exec.Command(d.bin(), args...) // 不绑定请求的 ctx：进程比启动它的 HTTP 请求活得久
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &dockerProc{d: d, cname: cname(id), pidRef: pidRef, cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

// ---------- 客户端 ----------

// StartProc 启动会话进程，返回进程 ID。
func (c *Client) StartProc(ctx context.Context, id string, spec ProcSpec) (string, error) {
	b, _ := json.Marshal(spec)
	out, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes/"+id+"/procs", strings.NewReader(string(b)), "application/json")
	if err != nil {
		return "", err
	}
	var r struct{ ProcID string }
	if err := json.Unmarshal(out, &r); err != nil || r.ProcID == "" {
		return "", errors.New("节点没有返回进程 ID")
	}
	return r.ProcID, nil
}

// ProcStream 打开进程的事件流，逐行回调 fn（不含心跳），直到进程退出（收到 exit 事件）、ctx 取消或连接断开。
func (c *Client) ProcStream(ctx context.Context, id, pid string, fn func(ProcEvent)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint+"/v1/sandboxes/"+id+"/procs/"+pid+"/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := &http.Client{Transport: c.HTTP.Transport} // 长连接：不设总超时
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("打开进程流失败（%d）：%s", resp.StatusCode, e.Error)
	}
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, rerr := readLine(br)
		if line != "" {
			var ev ProcEvent
			if json.Unmarshal([]byte(line), &ev) == nil && ev.T != "ping" {
				fn(ev)
				if ev.T == "exit" {
					return nil
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && ctx.Err() == nil {
				return errors.New("进程流意外结束")
			}
			return rerr
		}
	}
}

// WriteStdin 向进程标准输入写入数据。
func (c *Client) WriteStdin(ctx context.Context, id, pid string, data []byte) error {
	_, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes/"+id+"/procs/"+pid+"/stdin", strings.NewReader(string(data)), "application/octet-stream")
	return err
}

// SignalProc 给进程发信号（INT | TERM | KILL）。
func (c *Client) SignalProc(ctx context.Context, id, pid, sig string) error {
	_, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes/"+id+"/procs/"+pid+"/signal", strings.NewReader(`{"signal":`+strconv.Quote(sig)+`}`), "application/json")
	return err
}

// CloseProc 关闭进程（关标准输入 → TERM → KILL）。
func (c *Client) CloseProc(ctx context.Context, id, pid string) error {
	_, _, err := c.do(ctx, http.MethodDelete, "/v1/sandboxes/"+id+"/procs/"+pid, nil, "")
	return err
}
