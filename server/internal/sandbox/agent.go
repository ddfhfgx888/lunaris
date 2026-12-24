// Package sandbox：沙箱节点上的 agent（HTTP + 容器运行时）以及后端调用它的客户端。
package sandbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

type Spec struct {
	ID        string  `json:"id"`        // 沙箱 ID（uuid）
	Workspace string  `json:"workspace"` // 持久化工作区标识（用户 ID，uuid）
	Image     string  `json:"image"`
	MemMB     int     `json:"memMB"`
	CPUs      float64 `json:"cpus"`
	Network   bool    `json:"network"`
}

type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
	TimedOut bool   `json:"timedOut"`
}

// Runtime 抽象容器运行时，便于测试替换。
type Runtime interface {
	Ensure(ctx context.Context, s Spec) error
	Exec(ctx context.Context, id, cmd string, timeout time.Duration, stdin []byte) (ExecResult, error)
	Stop(ctx context.Context, id string) error
	Remove(ctx context.Context, id, purgeWorkspace string) error
	Count(ctx context.Context) (int, error)
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var imageRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,200}$`)

const (
	maxOutput = 64 << 10
	// MaxFileRead 是 GET /files 单次读取的上限（二进制安全）；超过时返回 413，不再静默截断
	MaxFileRead = 32 << 20
	workspace   = "/workspace"
)

// FileReader 是可选的运行时能力：二进制安全地读取整个文件（不受 Exec 输出 64KB 上限影响）。
// 未实现时 agent 退回用 Exec 的 cat（只适合小文件）。
type FileReader interface {
	ReadFile(ctx context.Context, id, p string, max int) (data []byte, truncated bool, err error)
}

// ReadFile 用 docker exec cat 读取文件，最多 max 字节；超出时 truncated=true。
func (d *Docker) ReadFile(ctx context.Context, id, p string, max int) ([]byte, bool, error) {
	if !uuidRe.MatchString(id) {
		return nil, false, errors.New("无效的沙箱标识")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, d.bin(), "exec", "-e", "LC_ALL=C.UTF-8", "-w", workspace, cname(id), "cat", "--", p) // UTF-8：报错里的中文文件名不转成 \346 这样的写法
	var out, errb limitedBuf
	out.max, errb.max = max, maxOutput
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			msg := strings.TrimSpace(errb.b.String())
			if strings.Contains(msg, "No such file or directory") {
				msg = "文件不存在：" + p
			}
			return nil, false, errors.New(msg)
		}
		return nil, false, err
	}
	return out.b.Bytes(), out.truncated, nil
}

// ---------- Docker 实现 ----------

type Docker struct {
	Bin          string // docker 可执行文件
	DefaultImage string
	User         string // 容器内运行用户，默认 1000:1000
	// EgressNet 非空时，“无网络”的沙箱改为加入这个 Docker 网络（应为 --internal 网络：没有外网路由，
	// 只能访问宿主上的 Lunaris 转发，见 gateway.go 与 docs/pi-desktop-integration.md）。空 = 保持 --network none。
	EgressNet string
	// InternetNet 是“允许出网”的沙箱加入的 Docker 网络（默认 lunaris-egress）。它必须由节点上的防火墙脚本
	// （infra/sandbox/lunaris-sandbox-fw.sh）创建，并带标签 lunaris.egress=guarded：该脚本同时装好了
	// “禁止访问内网 / WireGuard / 元数据地址 / 宿主本机”的规则。网络不存在或没有标签时拒绝创建容器（失败即关闭），
	// 绝不退回默认 bridge。
	InternetNet string
	// DNS 是联网沙箱用的公共解析器；空 = 1.1.1.1、8.8.8.8。有的网络连不上这两个，安装脚本会改用节点自己的公共解析器。
	DNS []string
	// DNSOverTCP：路由器拦截对外 UDP 53 的网络里，让容器用 TCP 查询（glibc 的 use-vc）。
	DNSOverTCP bool
}

// ParseDNS 解析逗号分隔的解析器地址。只接受公网 IP：内网解析器会被出网防火墙拦住，也不该暴露给沙箱。
func ParseDNS(s string) ([]string, error) {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		ip, err := netip.ParseAddr(f)
		if err != nil || netguard.IsBlocked(ip) {
			return nil, fmt.Errorf("%q 不是公网 IP", f)
		}
		out = append(out, ip.String())
	}
	return out, nil
}

func (d *Docker) internetNet() string {
	if d.InternetNet == "" {
		return "lunaris-egress"
	}
	return d.InternetNet
}

func (d *Docker) bin() string {
	if d.Bin == "" {
		return "docker"
	}
	return d.Bin
}

func (d *Docker) run(ctx context.Context, stdin []byte, args ...string) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, d.bin(), args...)
	var out, errb limitedBuf
	out.max, errb.max = maxOutput, maxOutput
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code, err = ee.ExitCode(), nil
		}
	}
	return out.String(), errb.String(), code, err
}

type limitedBuf struct {
	b         bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuf) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		if len(p) > room {
			l.b.Write(p[:room])
			l.truncated = true
		} else {
			l.b.Write(p)
		}
	} else {
		l.truncated = true
	}
	return len(p), nil // 超出部分丢弃但不报错，避免子进程因管道写失败而卡住
}
func (l *limitedBuf) String() string {
	if l.truncated {
		return l.b.String() + "\n…（输出已截断）"
	}
	return l.b.String()
}

func cname(id string) string { return "lx-" + id }

func (d *Docker) Ensure(ctx context.Context, s Spec) error {
	if !uuidRe.MatchString(s.ID) || !uuidRe.MatchString(s.Workspace) {
		return errors.New("无效的沙箱或工作区标识")
	}
	img := s.Image
	if img == "" {
		img = d.DefaultImage
	}
	if !imageRe.MatchString(img) {
		return errors.New("无效的镜像名")
	}
	netName := "none"
	dns := false
	if s.Network {
		netName = d.internetNet()
		dns = true
	} else if d.EgressNet != "" {
		netName = d.EgressNet
	}
	out, _, code, err := d.run(ctx, nil, "inspect", "-f", "{{.State.Running}} {{.HostConfig.NetworkMode}}", cname(s.ID))
	if err != nil {
		return err
	}
	if code == 0 { // 已存在
		f := strings.Fields(out)
		if len(f) == 2 && f[1] == netName {
			if f[0] == "true" {
				return nil
			}
			_, e, code, err := d.run(ctx, nil, "start", cname(s.ID))
			if err != nil || code != 0 {
				return fmt.Errorf("启动容器失败：%s %v", strings.TrimSpace(e), err)
			}
			return nil
		}
		// 网络设置与现有容器不一致（管理员切换了“允许出网”）：删除容器重建，工作区卷保留。
		if _, e, code, err := d.run(ctx, nil, "rm", "-f", cname(s.ID)); err != nil || code != 0 {
			return fmt.Errorf("重建容器失败：%s %v", strings.TrimSpace(e), err)
		}
	}
	if s.Network {
		lbl, _, code, err := d.run(ctx, nil, "network", "inspect", "-f", `{{index .Labels "lunaris.egress"}}`, netName)
		if err != nil {
			return err
		}
		if code != 0 || strings.TrimSpace(lbl) != "guarded" {
			return errors.New("沙箱出网网络未就绪（节点上没有带防火墙保护的 " + netName + " 网络），已拒绝开启联网")
		}
	}
	mem := s.MemMB
	if mem < 128 || mem > 4096 {
		mem = 512
	}
	cpus := s.CPUs
	if cpus <= 0 || cpus > 4 {
		cpus = 1
	}
	user := d.User
	if user == "" {
		user = "1000:1000"
	}
	args := []string{"run", "-d", "--name", cname(s.ID), "--label", "lunaris=1", "--hostname", "sandbox",
		"--memory", strconv.Itoa(mem) + "m", "--memory-swap", strconv.Itoa(mem) + "m", "--cpus", strconv.FormatFloat(cpus, 'f', 1, 64),
		"--pids-limit", "256", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--network", netName,
		"-v", "lx-ws-" + s.Workspace + ":" + workspace, "-w", workspace, "--tmpfs", "/tmp:rw,size=256m", "-u", user,
		img, "sleep", "infinity"}
	if dns { // 用公共解析器：不依赖也不暴露宿主 / 局域网的 DNS
		servers := d.DNS
		if len(servers) == 0 {
			servers = []string{"1.1.1.1", "8.8.8.8"}
		}
		tail := append([]string{}, args[len(args)-3:]...)
		args = args[:len(args)-3]
		for _, ip := range servers {
			args = append(args, "--dns", ip)
		}
		if d.DNSOverTCP {
			args = append(args, "--dns-option", "use-vc")
		}
		args = append(args, tail...)
	}
	_, e, code, err := d.run(ctx, nil, args...)
	if err != nil || code != 0 {
		return fmt.Errorf("创建容器失败：%s %v", strings.TrimSpace(e), err)
	}
	return nil
}

// execMark 是每次执行带上的环境变量，子进程都会继承；停止时据此找出这次执行的所有进程（包括放到后台的）。
const execMark = "LUNARIS_EXEC"

// 扫两遍：第一遍期间可能又派生了新进程
const killMarked = `for n in 1 2; do for p in /proc/[0-9]*; do if tr '\0' '\n' <"$p/environ" 2>/dev/null | grep -qx "$1"; then kill -9 "${p#/proc/}" 2>/dev/null; fi; done; done; true`

func (d *Docker) Exec(ctx context.Context, id, cmd string, timeout time.Duration, stdin []byte) (ExecResult, error) {
	if !uuidRe.MatchString(id) {
		return ExecResult{}, errors.New("无效的沙箱标识")
	}
	secs := int(timeout.Seconds())
	if secs < 1 {
		secs = 1
	}
	cctx, cancel := context.WithTimeout(ctx, timeout+10*time.Second)
	defer cancel()
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	run := hex.EncodeToString(rnd[:])
	args := []string{"exec", "-e", execMark + "=" + run}
	if stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, "-w", workspace, cname(id), "timeout", "-s", "KILL", strconv.Itoa(secs), "sh", "-c", cmd)
	start := time.Now()
	o, e, code, err := d.run(cctx, stdin, args...)
	if cctx.Err() != nil { // 用户点了停止或连接断开：结束 docker exec 客户端并不会结束容器里的命令，要另外结束
		kctx, kcancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer kcancel()
		_, _, _, _ = d.run(kctx, nil, "exec", cname(id), "sh", "-c", killMarked, "sh", execMark+"="+run)
		return ExecResult{}, cctx.Err()
	}
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{Stdout: o, Stderr: e, ExitCode: code, TimedOut: (code == 137 || code == 124) && time.Since(start) >= timeout-time.Second}, nil
}

func (d *Docker) Stop(ctx context.Context, id string) error {
	if !uuidRe.MatchString(id) {
		return errors.New("无效的沙箱标识")
	}
	_, _, _, err := d.run(ctx, nil, "stop", "-t", "2", cname(id))
	return err
}

func (d *Docker) Remove(ctx context.Context, id, purge string) error {
	if !uuidRe.MatchString(id) || (purge != "" && !uuidRe.MatchString(purge)) {
		return errors.New("无效的标识")
	}
	_, _, _, err := d.run(ctx, nil, "rm", "-f", cname(id))
	if err == nil && purge != "" {
		_, _, _, err = d.run(ctx, nil, "volume", "rm", "-f", "lx-ws-"+purge)
	}
	return err
}

func (d *Docker) Count(ctx context.Context) (int, error) {
	o, _, _, err := d.run(ctx, nil, "ps", "-q", "--filter", "label=lunaris=1")
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(o)), nil
}

// ---------- Agent HTTP ----------

// cleanPath 把路径限制在 /workspace 之内。
func cleanPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("缺少 path")
	}
	if !path.IsAbs(p) {
		p = path.Join(workspace, p)
	}
	p = path.Clean(p)
	if p != workspace && !strings.HasPrefix(p, workspace+"/") {
		return "", errors.New("路径必须在 /workspace 内")
	}
	return p, nil
}

// AgentOptions 是 agent 的可选配置。
type AgentOptions struct {
	// GatewayURL：容器内访问 Lunaris /v1 的转发地址（如 http://10.88.0.1:7071），会话进程 gateway=true 时注入为 LUNARIS_GATEWAY_URL。
	GatewayURL string
}

func NewAgentHandler(rt Runtime, token string) http.Handler {
	return NewAgentHandlerWith(rt, token, AgentOptions{})
}

// NewAgentHandlerWith 同 NewAgentHandler，带可选配置（会话进程的 Lunaris 转发地址等）。
func NewAgentHandlerWith(rt Runtime, token string, opt AgentOptions) http.Handler {
	mux := http.NewServeMux()
	procs := &procManager{}
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				jerr(w, http.StatusUnauthorized, "未授权")
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /healthz", auth(func(w http.ResponseWriter, r *http.Request) {
		n, err := rt.Count(r.Context())
		if err != nil {
			jerr(w, http.StatusServiceUnavailable, "容器运行时不可用："+err.Error())
			return
		}
		jok(w, map[string]any{"ok": true, "containers": n})
	}))
	mux.HandleFunc("POST /v1/sandboxes", auth(func(w http.ResponseWriter, r *http.Request) {
		var s Spec
		if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&s) != nil {
			jerr(w, http.StatusBadRequest, "请求无效")
			return
		}
		if err := rt.Ensure(r.Context(), s); err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", auth(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Cmd        string `json:"cmd"`
			TimeoutSec int    `json:"timeoutSec"`
			Stdin      string `json:"stdin"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in) != nil || in.Cmd == "" {
			jerr(w, http.StatusBadRequest, "请求无效")
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<10)) // 读完请求体，客户端断开时 r.Context() 才会取消
		if in.TimeoutSec <= 0 || in.TimeoutSec > 300 {
			in.TimeoutSec = 60
		}
		var stdin []byte
		if in.Stdin != "" {
			stdin = []byte(in.Stdin)
		}
		res, err := rt.Exec(r.Context(), r.PathValue("id"), in.Cmd, time.Duration(in.TimeoutSec)*time.Second, stdin)
		if err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, res)
	}))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/files", auth(func(w http.ResponseWriter, r *http.Request) {
		p, err := cleanPath(r.URL.Query().Get("path"))
		if err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			jerr(w, http.StatusBadRequest, "读取请求失败")
			return
		}
		res, err := rt.Exec(r.Context(), r.PathValue("id"), "mkdir -p "+shq(path.Dir(p))+" && cat > "+shq(p), 30*time.Second, body)
		if err != nil || res.ExitCode != 0 {
			jerr(w, http.StatusBadRequest, "写入失败："+strings.TrimSpace(res.Stderr))
			return
		}
		jok(w, map[string]any{"ok": true, "size": len(body)})
	}))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files", auth(func(w http.ResponseWriter, r *http.Request) {
		p, err := cleanPath(r.URL.Query().Get("path"))
		if err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		if fr, ok := rt.(FileReader); ok {
			b, truncated, err := fr.ReadFile(r.Context(), r.PathValue("id"), p, MaxFileRead)
			if err != nil {
				jerr(w, http.StatusNotFound, "读取失败："+err.Error())
				return
			}
			if truncated {
				jerr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件超过 %dMB，无法读取", MaxFileRead>>20))
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Lunaris-File-Size", strconv.Itoa(len(b)))
			_, _ = w.Write(b)
			return
		}
		res, err := rt.Exec(r.Context(), r.PathValue("id"), "cat -- "+shq(p), 30*time.Second, nil)
		if err != nil || res.ExitCode != 0 {
			jerr(w, http.StatusNotFound, "读取失败："+strings.TrimSpace(res.Stderr))
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, res.Stdout)
	}))
	procs.routes(mux, rt, auth, opt.GatewayURL)
	mux.HandleFunc("POST /v1/sandboxes/{id}/stop", auth(func(w http.ResponseWriter, r *http.Request) {
		procs.killSandbox(r.PathValue("id"))
		if err := rt.Stop(r.Context(), r.PathValue("id")); err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}", auth(func(w http.ResponseWriter, r *http.Request) {
		procs.killSandbox(r.PathValue("id"))
		if err := rt.Remove(r.Context(), r.PathValue("id"), r.URL.Query().Get("purge")); err != nil {
			jerr(w, http.StatusBadRequest, err.Error())
			return
		}
		jok(w, map[string]any{"ok": true})
	}))
	return mux
}

// shq 对 shell 参数加单引号。
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func jok(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func jerr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg})
}
