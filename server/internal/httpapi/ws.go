package httpapi

import (
	"context"
	"crypto/hmac"
	crand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 桌面端 WebSocket：服务端把本地工具调用下发给用户已连接的桌面客户端，并等待结果。
// 消息格式见 api/ws.md；proto=2（设备注册 + HMAC 挑战）见 api/CHANGES.md §50。

type wsTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// wsRoot 是电脑端上报的、允许远程访问的授权目录（只有本地 id 与显示名，不含完整路径）。
type wsRoot struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Writable bool   `json:"writable,omitempty"`
}

// wsState 是电脑端在 auth / state 消息里上报的远程控制状态。
type wsState struct {
	RemoteEnabled bool     `json:"remoteEnabled"`
	RemoteMode    string   `json:"remoteMode"` // 电脑端允许的最高远程档 plan|ask|auto
	Roots         []wsRoot `json:"roots"`
	AppVersion    string   `json:"appVersion"`
}

// wsOrigin 告诉电脑端这次调用从哪里来：remote=true 时电脑端套用远程策略（而不是本机策略）。
type wsOrigin struct {
	Remote     bool   `json:"remote"`
	Client     string `json:"client,omitempty"`     // 发起端平台：web | android | windows …
	ClientName string `json:"clientName,omitempty"` // 发起端显示名（可空）
	ChatID     string `json:"chatId,omitempty"`
	UserText   string `json:"userText,omitempty"` // 本轮用户原话的前 200 字，显示在确认卡上
}

// wsPolicy 是服务端对这次调用的要求。阶段 1 远程只有 plan（只读）档；forceConfirm 为“读过外部内容后的写入 / 命令强制确认”预留。
type wsPolicy struct {
	Mode          string `json:"mode"`      // plan | ask | auto | turbo
	ConfirmAt     string `json:"confirmAt"` // device | origin | either
	ForceConfirm  bool   `json:"forceConfirm,omitempty"`
	Reason        string `json:"reason,omitempty"`
	UntrustedSeen bool   `json:"untrustedSeen,omitempty"` // 本轮工具结果里已出现过不可信内容（文件内容、网页等）
}

type wsMsg struct {
	Type   string          `json:"type"`
	ID     string          `json:"id,omitempty"`
	Tool   string          `json:"tool,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Tools  []wsTool        `json:"tools,omitempty"`
	OK     bool            `json:"ok,omitempty"`
	Output string          `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
	Device string          `json:"deviceId,omitempty"`
	// proto=2 新增（旧客户端忽略即可）
	Proto      int       `json:"proto,omitempty"`
	Nonce      string    `json:"nonce,omitempty"`
	ServerTime int64     `json:"serverTime,omitempty"`
	Secret     string    `json:"deviceSecret,omitempty"` // 只在首次注册的 hello 里出现一次
	Registered bool      `json:"registered,omitempty"`   // hello：本次连接新注册了设备
	Sig        string    `json:"sig,omitempty"`
	State      *wsState  `json:"state,omitempty"`
	Code       string    `json:"code,omitempty"`
	LocalToken string    `json:"localToken,omitempty"`
	Name       string    `json:"name,omitempty"`
	Origin     *wsOrigin `json:"origin,omitempty"`
	Policy     *wsPolicy `json:"policy,omitempty"`
	Deadline   int64     `json:"deadline,omitempty"` // 毫秒时间戳：超过即视为超时，服务端会发 tool.cancel
	Reason     string    `json:"reason,omitempty"`
	Stage      string    `json:"stage,omitempty"`
}

type wsConn struct {
	userID, deviceID, name string
	c                      *websocket.Conn
	mu                     sync.Mutex
	tools                  []wsTool
	registeredAt           time.Time
	pending                map[string]chan wsMsg
	// proto=2：已通过设备认证；legacy 连接只能本机自用，不能被远程选中
	proto      int
	localToken string // 电脑端自己的界面发请求时带上（X-Device-Proof），用于证明“本机来源”
	platform   string
	ip         string
	state      wsState
	remoteChat string // 正在占用远程任务槽的对话
	remoteRefs int
	closed     chan struct{}
	closeOnce  sync.Once
}

func (c *wsConn) legacy() bool { return c.proto < 2 }

// markClosed 让所有在途调用立即失败。
func (c *wsConn) markClosed() { c.closeOnce.Do(func() { close(c.closed) }) }

func (c *wsConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *wsConn) snapshot() (st wsState, tools []wsTool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st = c.state
	st.Roots = append([]wsRoot(nil), c.state.Roots...)
	return st, append([]wsTool(nil), c.tools...)
}

func (c *wsConn) hasTool(name string) bool {
	if c == nil || c.isClosed() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

type hub struct {
	mu    sync.Mutex
	conns map[string][]*wsConn // userID → 连接
}

// add 加入连接；proto=2 同一设备只允许一条连接，返回被顶掉的旧连接（由调用方关闭）。
func (h *hub) add(c *wsConn) (kicked []*wsConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns == nil {
		h.conns = map[string][]*wsConn{}
	}
	keep := h.conns[c.userID][:0:0]
	for _, x := range h.conns[c.userID] {
		if !c.legacy() && !x.legacy() && x.deviceID == c.deviceID {
			kicked = append(kicked, x)
			continue
		}
		keep = append(keep, x)
	}
	h.conns[c.userID] = append(keep, c)
	return kicked
}

func (h *hub) remove(c *wsConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.conns[c.userID]
	for i, x := range l {
		if x == c {
			h.conns[c.userID] = append(l[:i:i], l[i+1:]...)
			break
		}
	}
	if len(h.conns[c.userID]) == 0 {
		delete(h.conns, c.userID)
	}
}

func (h *hub) list(userID string) []*wsConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*wsConn(nil), h.conns[userID]...)
}

// pickLocal 找“请求来自该设备自己的本机连接”：
//   - proto=2：请求带的 proof（X-Device-Proof）等于某条已认证连接的 localToken；deviceID 非空时还须是同一台；
//   - 旧客户端（proto=1）：请求带的 deviceId 等于某条旧连接的 deviceId（服务端不再在任何列表里返回这个 id）。
func (h *hub) pickLocal(userID, deviceID, proof string) *wsConn {
	var best *wsConn
	for _, c := range h.list(userID) {
		ok := false
		if proof != "" && !c.legacy() {
			ok = subtle.ConstantTimeCompare([]byte(proof), []byte(c.localToken)) == 1 && (deviceID == "" || deviceID == c.deviceID)
		} else if proof == "" && c.legacy() && deviceID != "" {
			ok = subtle.ConstantTimeCompare([]byte(deviceID), []byte(c.deviceID)) == 1
		}
		if !ok {
			continue
		}
		c.mu.Lock()
		newer := best == nil || c.registeredAt.After(best.registeredAt)
		c.mu.Unlock()
		if newer {
			best = c
		}
	}
	return best
}

// byDevice 返回已通过设备认证（proto=2）的这台设备的连接。
func (h *hub) byDevice(userID, deviceID string) *wsConn {
	for _, c := range h.list(userID) {
		if !c.legacy() && c.deviceID == deviceID && !c.isClosed() {
			return c
		}
	}
	return nil
}

// legacyHas 判断这个 id 是否是某条旧客户端连接的 id。
func (h *hub) legacyHas(userID, deviceID string) bool {
	for _, c := range h.list(userID) {
		if c.legacy() && c.deviceID == deviceID {
			return true
		}
	}
	return false
}

// hasTools 判断用户是否有注册了工具的连接；deviceID 非空时只看该设备。
func (h *hub) hasTools(userID, deviceID string) bool {
	for _, c := range h.list(userID) {
		c.mu.Lock()
		ok := len(c.tools) > 0 && (deviceID == "" || c.deviceID == deviceID)
		c.mu.Unlock()
		if ok {
			return true
		}
	}
	return false
}

// kick 断开这台设备的所有连接（吊销时）。
func (h *hub) kick(userID, deviceID, code, msg string) {
	for _, c := range h.list(userID) {
		if !c.legacy() && c.deviceID == deviceID {
			c.fail(code, msg)
		}
	}
}

// acquireRemote 占用设备的远程任务槽：每台设备同一时间只服务一个远程会话（同一对话可重入）。
func (c *wsConn) acquireRemote(chatID string) (ok bool, busyChat string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remoteChat != "" && c.remoteChat != chatID {
		return false, c.remoteChat
	}
	c.remoteChat = chatID
	c.remoteRefs++
	return true, ""
}

func (c *wsConn) releaseRemote() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remoteRefs--; c.remoteRefs <= 0 {
		c.remoteRefs, c.remoteChat = 0, ""
	}
}

func (c *wsConn) displayName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.name
}

func (c *wsConn) busyChat() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remoteChat
}

func (c *wsConn) write(ctx context.Context, m wsMsg) error {
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.c.Write(ctx, websocket.MessageText, b)
}

// fail 发一条 error 后关闭连接。
func (c *wsConn) fail(code, msg string) {
	_ = c.write(context.Background(), wsMsg{Type: "error", Code: code, Error: msg})
	_ = c.c.Close(websocket.StatusPolicyViolation, code)
	c.markClosed()
}

var validToolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// 调用失败的固定文案：断线时写入 / 命令可能已经执行，不让模型盲目重试。
var (
	errDeviceGone  = errors.New("电脑已断开连接，这次操作是否已执行无法确认，请先用只读工具检查状态再决定是否重试。")
	errCallTimeout = errors.New("电脑在限定时间内没有返回结果，操作已取消")
)

// callOpts 是 tool.call 的附加字段；零值等同旧行为（本机自用、5 分钟）。
type callOpts struct {
	Origin  *wsOrigin
	Policy  *wsPolicy
	Timeout time.Duration
}

// localCallTimeout 是本机自用调用的上限（人就在电脑前，可能要确认）；远程见 remoteCallTimeout。
const localCallTimeout = 5 * time.Minute

func randID() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return hex.EncodeToString(b)
}

// call 向桌面端下发一次工具调用并等待结果。用户可能要在桌面端确认，所以等待时间较长。
// 连接断开时立即返回 errDeviceGone；超时或请求方离开时发 tool.cancel。
func (c *wsConn) call(ctx context.Context, tool string, args json.RawMessage, opt callOpts) (string, error) {
	if c.isClosed() {
		return "", errDeviceGone
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = localCallTimeout
	}
	id := "rc-" + randID() // 128 位随机，不可猜
	ch := make(chan wsMsg, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()

	origin := opt.Origin
	if origin == nil {
		origin = &wsOrigin{Remote: false}
	}
	deadline := time.Now().Add(timeout)
	if err := c.write(ctx, wsMsg{Type: "tool.call", ID: id, Tool: tool, Args: args, Origin: origin, Policy: opt.Policy, Deadline: deadline.UnixMilli()}); err != nil {
		if c.isClosed() {
			return "", errDeviceGone
		}
		return "", errors.New("无法联系桌面端：" + err.Error())
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	cancel := func(reason string) {
		go func() { _ = c.write(context.Background(), wsMsg{Type: "tool.cancel", ID: id, Reason: reason}) }()
	}
	select {
	case r := <-ch:
		if !r.OK {
			if r.Error == "" {
				r.Error = "桌面端执行失败"
			}
			return "", errors.New(r.Error)
		}
		return r.Output, nil
	case <-c.closed:
		return "", errDeviceGone
	case <-timer.C:
		cancel("timeout")
		if opt.Origin == nil || !opt.Origin.Remote {
			mins := max(1, int(timeout/time.Minute))
			return "", fmt.Errorf("桌面端超过 %d 分钟没有响应", mins)
		}
		return "", errCallTimeout
	case <-ctx.Done():
		cancel("client_gone")
		return "", ctx.Err()
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// desktopTools 把桌面端注册的工具变成模型可调用的工具（名称加 local__ 前缀，避免与服务端工具冲突）。只用于本机自用。
func (s *Server) desktopTools(c *wsConn, mode string) map[string]serverTool {
	if mode != "ask" && mode != "auto" && mode != "turbo" && mode != "plan" {
		mode = "ask"
	}
	out := map[string]serverTool{}
	_, tools := c.snapshot()
	for _, t := range tools {
		t := t
		name := "local__" + t.Name
		var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
		if len(t.InputSchema) > 0 {
			_ = json.Unmarshal(t.InputSchema, &schema)
		}
		callTimeout := localCallTimeout
		if t.Name == "pi_code" {
			callTimeout = threadRunTimeout
		}
		out[name] = serverTool{
			def:   gateway.ToolDef{Name: name, Description: trunc("[本机] "+t.Description, 1000), Parameters: schema},
			label: "本机 · " + t.Name,
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				res, err := c.call(ctx, t.Name, args, callOpts{
					Policy:  &wsPolicy{Mode: mode, ConfirmAt: "device", UntrustedSeen: env.untrustedSeen},
					Timeout: callTimeout,
				})
				return trunc(res, 50000), err
			},
		}
	}
	return out
}

// ---------- 设备认证（proto=2） ----------

// deviceKey 由设备密钥派生 HMAC 密钥：SHA-256(deviceSecret)。服务端只保存它的十六进制（secret_hash），不保存密钥原文。
func deviceKey(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// deviceSig = hex(HMAC-SHA256(key = SHA-256(deviceSecret), message = nonce + deviceId))。
func deviceSig(key []byte, nonce, deviceID string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(nonce + deviceID))
	return hex.EncodeToString(m.Sum(nil))
}

// wsAuthTimeout 是 hello 之后等待 auth 的上限；wsRecheckEvery 是连接期间复查令牌版本与吊销状态的间隔。
var (
	wsAuthTimeout  = 10 * time.Second
	wsRecheckEvery = 5 * time.Minute
)

const defaultMaxDevices = 10

var platformRe = regexp.MustCompile(`^[a-z0-9_-]{1,20}$`)

// normState 校验并规范化电脑端上报的状态。
func normState(in *wsState) wsState {
	st := wsState{RemoteMode: "ask"}
	if in == nil {
		return st
	}
	st.RemoteEnabled = in.RemoteEnabled
	switch in.RemoteMode {
	case "plan", "ask", "auto":
		st.RemoteMode = in.RemoteMode
	case "":
	default:
		st.RemoteMode = "plan"
	}
	st.AppVersion = trunc(strings.TrimSpace(in.AppVersion), 40)
	seen := map[string]bool{}
	for _, r := range in.Roots {
		id, label := trunc(strings.TrimSpace(r.ID), 40), trunc(strings.TrimSpace(r.Label), 60)
		if id == "" || seen[id] || len(st.Roots) >= 50 {
			continue
		}
		if label == "" {
			label = id
		}
		seen[id] = true
		st.Roots = append(st.Roots, wsRoot{ID: id, Label: label, Writable: r.Writable})
	}
	return st
}

func (s *Server) saveDeviceState(ctx context.Context, c *wsConn) {
	st, _ := c.snapshot()
	roots, _ := json.Marshal(nonNilSlice(st.Roots))
	_, _ = s.DB.Exec(ctx, `UPDATE devices SET remote_enabled=$2, remote_max=$3, roots=$4, version=COALESCE(NULLIF($5,''),version), last_seen_at=now() WHERE id=$1`,
		c.deviceID, st.RemoteEnabled, st.RemoteMode, roots, st.AppVersion)
}

func nonNilSlice[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// deviceHandshake 完成 proto=2 的设备注册 / HMAC 挑战。失败时已向客户端发 error 并关闭连接，返回 false。
func (s *Server) deviceHandshake(ctx context.Context, r *http.Request, conn *websocket.Conn, c *wsConn, uid string) bool {
	writeMsg := func(m wsMsg) error { return c.write(ctx, m) }
	reject := func(code, msg string) bool {
		_ = writeMsg(wsMsg{Type: "error", Code: code, Error: msg})
		_ = conn.Close(websocket.StatusPolicyViolation, code)
		return false
	}
	q := r.URL.Query()
	devID := strings.TrimSpace(r.Header.Get("X-Device-Id"))
	if devID == "" {
		devID = strings.TrimSpace(q.Get("deviceId"))
	}
	name := strings.TrimSpace(q.Get("device"))
	if name == "" {
		name = "desktop"
	}
	c.platform = q.Get("platform")
	if !platformRe.MatchString(c.platform) {
		c.platform = "windows"
	}
	version := trunc(q.Get("version"), 40)

	var hash, dbName string
	var revoked *time.Time
	known := uuidRe.MatchString(devID) &&
		s.DB.QueryRow(ctx, `SELECT secret_hash, name, revoked_at FROM devices WHERE id=$1 AND user_id=$2`, devID, uid).Scan(&hash, &dbName, &revoked) == nil
	if known && revoked != nil {
		return reject("device.revoked", "这台电脑已被解绑，请在客户端里重新连接（会重新注册）")
	}
	secret := ""
	if !known {
		limit := s.planGate(ctx, uid, "").limits().MaxDevices
		if limit <= 0 {
			limit = defaultMaxDevices
		}
		if s.countDevices(ctx, uid) >= limit {
			return reject("device.limit_reached", "已注册的电脑数量达到上限（"+itoa(limit)+" 台），请先在“设置 → 设备”里解绑不用的电脑")
		}
		b := make([]byte, 32)
		_, _ = crand.Read(b)
		secret = base64.RawURLEncoding.EncodeToString(b)
		hash = hex.EncodeToString(deviceKey(secret))
		dbName = trunc(name, 60)
		if err := s.DB.QueryRow(ctx, `INSERT INTO devices (user_id, name, platform, version, proto, secret_hash, last_ip) VALUES ($1,$2,$3,$4,2,$5,$6) RETURNING id::text`,
			uid, dbName, c.platform, version, hash, clientIP(r)).Scan(&devID); err != nil {
			return reject("internal", "服务器错误")
		}
		s.auditUser(r, uid, "device.register", "device", devID, map[string]any{"name": dbName, "platform": c.platform})
	}
	nb := make([]byte, 32)
	_, _ = crand.Read(nb)
	nonce := base64.StdEncoding.EncodeToString(nb)
	if writeMsg(wsMsg{Type: "hello", Device: devID, Proto: 2, Nonce: nonce, ServerTime: time.Now().UnixMilli(), Secret: secret, Registered: secret != ""}) != nil {
		return false
	}
	actx, cancel := context.WithTimeout(ctx, wsAuthTimeout)
	_, data, err := conn.Read(actx)
	cancel()
	if err != nil {
		return reject("device.auth_failed", "设备认证超时")
	}
	var m wsMsg
	key, _ := hex.DecodeString(hash)
	if json.Unmarshal(data, &m) != nil || m.Type != "auth" || len(key) == 0 ||
		!hmac.Equal([]byte(strings.ToLower(m.Sig)), []byte(deviceSig(key, nonce, devID))) {
		s.auditUser(r, uid, "device.auth_failed", "device", devID, map[string]any{})
		return reject("device.auth_failed", "设备认证失败，请在客户端里重新连接（会重新注册）")
	}
	c.deviceID, c.name, c.proto = devID, dbName, 2
	c.state = normState(m.State)
	if c.state.AppVersion == "" {
		c.state.AppVersion = version
	}
	c.localToken = newToken()
	_, _ = s.DB.Exec(ctx, `UPDATE devices SET proto=2, platform=$2, last_ip=$3 WHERE id=$1`, devID, c.platform, c.ip)
	s.saveDeviceState(ctx, c)
	return writeMsg(wsMsg{Type: "auth.ok", Device: devID, Name: dbName, LocalToken: c.localToken}) == nil
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	proto2 := r.URL.Query().Get("proto") == "2"
	tok, _ := cutBearer(r.Header.Get("Authorization"))
	if tok == "" && r.URL.Query().Get("token") != "" {
		if proto2 { // 令牌放在 URL 里会进访问日志
			writeErr(w, http.StatusBadRequest, "ws.token_in_url", "proto=2 不支持 ?token=，请用 Authorization 头")
			return
		}
		tok = r.URL.Query().Get("token") // 旧客户端：不能自定义头的环境
	}
	claims, err := s.Signer.Parse(tok)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已过期")
		return
	}
	if a, derr := s.accountState(r.Context(), claims.UserID); derr != nil || !a.accepts(claims.TokenVersion) || a.MustChangePassword {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已失效，请重新登录")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // 原生客户端没有 Origin；鉴权靠令牌
	if err != nil {
		return
	}
	conn.SetReadLimit(4 << 20)
	defer conn.CloseNow()
	ctx := r.Context()
	device := r.URL.Query().Get("device")
	if device == "" {
		device = "desktop"
	}
	c := &wsConn{userID: claims.UserID, name: trunc(device, 60), c: conn, pending: map[string]chan wsMsg{}, proto: 1, closed: make(chan struct{}), ip: clientIP(r)}
	if proto2 {
		if !s.deviceHandshake(ctx, r, conn, c, claims.UserID) {
			return
		}
	} else {
		c.deviceID = r.URL.Query().Get("deviceId")
		if c.deviceID == "" {
			c.deviceID = newToken()[:12]
		}
	}
	for _, old := range s.hub.add(c) { // 同一设备的新连接顶掉旧连接，旧连接上未完成的调用按“断线”失败
		old.fail("device.replaced", "这台电脑在别处重新连接了")
	}
	defer func() {
		c.markClosed()
		s.hub.remove(c)
		if !c.legacy() {
			_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE devices SET last_seen_at=now() WHERE id=$1`, c.deviceID)
		}
	}()

	// 握手期间账号可能刚被停用：登记之后再看一次
	if a, derr := s.accountState(ctx, claims.UserID); derr == nil && !a.accepts(claims.TokenVersion) {
		c.fail("auth.invalid_token", "登录已失效，请重新登录")
		return
	}
	if c.legacy() {
		_ = c.write(ctx, wsMsg{Type: "hello", Device: c.deviceID})
	}
	// 心跳与复查：访问令牌只在握手时校验，连接期间定期检查令牌版本（改密码 / 退出所有设备）与设备吊销状态
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		re := time.NewTicker(wsRecheckEvery)
		defer re.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.closed:
				return
			case <-re.C:
				if a, derr := s.accountState(ctx, claims.UserID); derr == nil && (!a.accepts(claims.TokenVersion) || a.MustChangePassword) {
					c.fail("auth.invalid_token", "登录已失效，请重新登录")
					return
				}
				if !c.legacy() {
					var revoked bool
					if s.DB.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM devices WHERE id=$1`, c.deviceID).Scan(&revoked) != nil || revoked {
						c.fail("device.revoked", "这台电脑已被解绑")
						return
					}
				}
			case <-t.C:
				pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				cancel()
				if err != nil {
					conn.CloseNow()
					c.markClosed()
					return
				}
			}
		}
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m wsMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "tools.register":
			var ok []wsTool
			for _, t := range m.Tools {
				if validToolName.MatchString(t.Name) && len(ok) < 64 {
					ok = append(ok, t)
				}
			}
			c.mu.Lock()
			c.tools, c.registeredAt = ok, time.Now()
			c.mu.Unlock()
			_ = c.write(ctx, wsMsg{Type: "tools.registered", Output: itoa(len(ok))})
		case "state": // proto=2：电脑端开关远程控制、改授权目录或权限上限时上报（全量覆盖）
			if c.legacy() {
				continue
			}
			st := normState(m.State)
			c.mu.Lock()
			if st.AppVersion == "" {
				st.AppVersion = c.state.AppVersion
			}
			c.state = st
			c.mu.Unlock()
			s.saveDeviceState(ctx, c)
			_ = c.write(ctx, wsMsg{Type: "state.ok"})
		case "tool.result":
			c.mu.Lock()
			ch := c.pending[m.ID]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
		}
	}
}

func cutBearer(h string) (string, bool) {
	const p = "Bearer "
	if len(h) > len(p) && h[:len(p)] == p {
		return h[len(p):], true
	}
	return "", false
}
