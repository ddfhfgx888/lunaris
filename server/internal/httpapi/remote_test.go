package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// ---------- 假桌面客户端（proto=2） ----------

type fakeDesk struct {
	t      *testing.T
	c      *websocket.Conn
	ctx    context.Context
	hello  wsMsg
	id     string
	secret string
	local  string // auth.ok 下发的 localToken

	mu      sync.Mutex
	handler func(m wsMsg) (out string, ok bool, drop bool) // drop=true：不回结果，直接断开
	calls   chan wsMsg
}

func wsBase(e *env) string { return "ws" + strings.TrimPrefix(e.srv.URL, "http") + api5 + "/ws" }

// dialDesk 以 proto=2 连接；devID / secret 为空时注册新设备。sig 非 nil 时用它计算签名（测试重放 / 错误密钥）。
// 返回认证后的第一条消息（auth.ok 或 error）。
func dialDesk(t *testing.T, e *env, tok, devID, secret string, st *wsState, sig func(nonce, id, secret string) string) (*fakeDesk, wsMsg) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	h := http.Header{"Authorization": {"Bearer " + tok}}
	if devID != "" {
		h.Set("X-Device-Id", devID)
	}
	c, _, err := websocket.Dial(ctx, wsBase(e)+"?proto=2&device=office-pc&platform=windows&version=1.9.0", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	d := &fakeDesk{t: t, c: c, ctx: ctx, secret: secret, calls: make(chan wsMsg, 32)}
	m, err := d.read()
	if err != nil {
		t.Fatalf("hello: %v", err)
	}
	d.hello = m
	if m.Type == "error" {
		return d, m
	}
	if m.Type != "hello" || m.Proto != 2 || m.Nonce == "" || m.Device == "" {
		t.Fatalf("hello 不对: %+v", m)
	}
	d.id = m.Device
	if m.Secret != "" {
		d.secret = m.Secret
	}
	if sig == nil {
		sig = func(nonce, id, secret string) string { return deviceSig(deviceKey(secret), nonce, id) }
	}
	if st == nil {
		st = &wsState{RemoteEnabled: true, RemoteMode: "ask", Roots: []wsRoot{{ID: "r1", Label: "报告"}}, AppVersion: "1.9.0"}
	}
	d.send(wsMsg{Type: "auth", Sig: sig(m.Nonce, d.id, d.secret), State: st})
	r, err := d.read()
	if err != nil {
		return d, wsMsg{Type: "closed", Error: err.Error()}
	}
	if r.Type == "auth.ok" {
		d.local = r.LocalToken
	}
	return d, r
}

func (d *fakeDesk) read() (wsMsg, error) {
	_, data, err := d.c.Read(d.ctx)
	if err != nil {
		return wsMsg{}, err
	}
	var m wsMsg
	_ = json.Unmarshal(data, &m)
	return m, nil
}

func (d *fakeDesk) send(m wsMsg) {
	b, _ := json.Marshal(m)
	_ = d.c.Write(d.ctx, websocket.MessageText, b)
}

// register 声明工具（含写入 / 命令类，用于验证远程下不可见），然后开始在后台应答 tool.call。
func (d *fakeDesk) register() {
	d.t.Helper()
	schema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	d.send(wsMsg{Type: "tools.register", Tools: []wsTool{
		{Name: "fs_list", Description: "列目录", InputSchema: schema}, {Name: "fs_read", Description: "读文件", InputSchema: schema},
		{Name: "fs_write", Description: "写文件", InputSchema: schema}, {Name: "fs_delete", Description: "删除", InputSchema: schema},
		{Name: "shell", Description: "命令", InputSchema: schema}, {Name: "open_url", Description: "打开网页", InputSchema: schema},
	}})
	if m, err := d.read(); err != nil || m.Type != "tools.registered" || m.Output != "6" {
		d.t.Fatalf("tools.registered: %+v %v", m, err)
	}
	go func() {
		for {
			m, err := d.read()
			if err != nil {
				return
			}
			if m.Type != "tool.call" {
				continue
			}
			d.calls <- m
			d.mu.Lock()
			h := d.handler
			d.mu.Unlock()
			out, ok, drop := "远程文件内容 ABC", true, false
			if h != nil {
				out, ok, drop = h(m)
			}
			if drop {
				d.c.CloseNow()
				return
			}
			if ok {
				d.send(wsMsg{Type: "tool.result", ID: m.ID, OK: true, Output: out})
			} else {
				d.send(wsMsg{Type: "tool.result", ID: m.ID, OK: false, Error: out})
			}
		}
	}()
}

func (d *fakeDesk) setHandler(h func(m wsMsg) (string, bool, bool)) {
	d.mu.Lock()
	d.handler = h
	d.mu.Unlock()
}

// sendWith 发消息（可带额外请求头），返回状态码与完整响应体（SSE 文本或错误 JSON）。
func (e *env) sendWith(tok, chat string, body map[string]any, hdr map[string]string) (int, string) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/chats/"+chat+"/messages", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

type devItem struct {
	ID, DeviceID, Name, UnavailableReason string
	Online, Busy, Legacy, Selectable      bool
	RemoteEnabled, Current                bool
	Proto                                 int
	Tools                                 []string
	Capabilities                          struct {
		Remote      bool
		Mode        string
		RemoteTools []string
	}
}

func (e *env) devices(t *testing.T, tok string, hdr ...string) []devItem {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+api5+"/me/devices", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	if len(hdr) == 2 {
		req.Header.Set(hdr[0], hdr[1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("/me/devices: %d %s", resp.StatusCode, b)
	}
	return jsonOf[struct{ Data []devItem }](b).Data
}

func regUser(t *testing.T, e *env, email string) string {
	t.Helper()
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1"})
	if code != 201 {
		t.Fatalf("register %s: %d %s", email, code, b)
	}
	return jsonOf[tokenPair](b).AccessToken
}

func userIDOf(t *testing.T, e *env, email string) string {
	var id string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// ---------- 设备注册与认证 ----------

func TestRemoteDeviceAuth(t *testing.T) {
	e, _ := newEnv(t)
	tok := regUser(t, e, "a@x.com")
	tokB := regUser(t, e, "b@x.com")

	// proto=2 不接受 ?token=
	ctx := t.Context()
	if _, resp, err := websocket.Dial(ctx, wsBase(e)+"?proto=2&token="+tok, nil); err == nil || resp == nil || resp.StatusCode != 400 {
		t.Fatalf("proto=2 ?token= 应 400: %v %v", err, resp)
	}

	// 首次注册：hello 带 deviceSecret（只此一次）
	d1, r := dialDesk(t, e, tok, "", "", nil, nil)
	if r.Type != "auth.ok" || d1.hello.Secret == "" || !d1.hello.Registered || d1.local == "" || !uuidRe.MatchString(d1.id) {
		t.Fatalf("首次注册: hello=%+v r=%+v", d1.hello, r)
	}
	var hash string
	_ = e.s.DB.QueryRow(ctx, `SELECT secret_hash FROM devices WHERE id=$1`, d1.id).Scan(&hash)
	if hash == "" || strings.Contains(hash, d1.secret) || hash != sha256Hex(d1.secret) {
		t.Fatalf("服务端应只存密钥的 SHA-256: %q", hash)
	}
	ds := e.devices(t, tok, "X-Device-Proof", d1.local)
	if len(ds) != 1 || ds[0].ID != d1.id || ds[0].DeviceID != d1.id || !ds[0].Online || ds[0].Legacy || ds[0].Proto != 2 || !ds[0].RemoteEnabled || !ds[0].Current {
		t.Fatalf("设备列表: %+v", ds)
	}
	// 免登录与其它用户：看不到
	if c, _ := e.call("GET", api5+"/me/devices", "", nil); c != 401 {
		t.Fatalf("未登录应 401: %d", c)
	}
	if ds := e.devices(t, tokB); len(ds) != 0 {
		t.Fatalf("其它用户不应看到: %+v", ds)
	}
	if c, b := e.call("PATCH", api5+"/me/devices/"+d1.id, tokB, map[string]any{"name": "x"}); c != 404 || errCode(b) != "device.not_found" {
		t.Fatalf("改别人的设备应 404: %d %s", c, b)
	}
	if c, b := e.call("DELETE", api5+"/me/devices/"+d1.id, tokB, nil); c != 404 || errCode(b) != "device.not_found" {
		t.Fatalf("删别人的设备应 404: %d %s", c, b)
	}
	// 别的用户拿这个 deviceId 连接：视为新注册（不会冒充）
	dB, rB := dialDesk(t, e, tokB, d1.id, "", nil, func(n, id, s string) string { return deviceSig(deviceKey(s), n, id) })
	if rB.Type != "auth.ok" || dB.id == d1.id || !dB.hello.Registered {
		t.Fatalf("别人的 deviceId 应注册为新设备: %+v %+v", dB.hello, rB)
	}

	// 已注册设备重连：没有新密钥；旧连接被顶掉
	d2, r := dialDesk(t, e, tok, d1.id, d1.secret, nil, nil)
	if r.Type != "auth.ok" || d2.hello.Secret != "" || d2.hello.Registered || d2.id != d1.id || d2.local == d1.local {
		t.Fatalf("重连: hello=%+v r=%+v", d2.hello, r)
	}
	if m, err := d1.read(); err == nil && (m.Type != "error" || m.Code != "device.replaced") {
		t.Fatalf("旧连接应收到 device.replaced: %+v", m)
	}

	// 重放：用上一次握手的 nonce 签名
	oldNonce := d2.hello.Nonce
	_, r = dialDesk(t, e, tok, d1.id, d1.secret, nil, func(_, id, s string) string { return deviceSig(deviceKey(s), oldNonce, id) })
	if r.Type != "error" || r.Code != "device.auth_failed" {
		t.Fatalf("重放应失败: %+v", r)
	}
	// 错误密钥
	_, r = dialDesk(t, e, tok, d1.id, "wrong-secret", nil, nil)
	if r.Type != "error" || r.Code != "device.auth_failed" {
		t.Fatalf("错误密钥应失败: %+v", r)
	}
	// auth 超时
	old := wsAuthTimeout
	wsAuthTimeout = 300 * time.Millisecond
	_, r = dialDesk(t, e, tok, d1.id, d1.secret, nil, func(n, id, s string) string {
		time.Sleep(800 * time.Millisecond)
		return deviceSig(deviceKey(s), n, id)
	})
	wsAuthTimeout = old
	if r.Type == "auth.ok" {
		t.Fatalf("超时后不应认证成功: %+v", r)
	}
	// 失败的握手不影响已认证的连接
	time.Sleep(100 * time.Millisecond)
	if ds := e.devices(t, tok); len(ds) != 1 || !ds[0].Online {
		t.Fatalf("d2 应仍在线: %+v", ds)
	}

	// 改名
	if c, b := e.call("PATCH", api5+"/me/devices/"+d1.id, tok, map[string]any{"name": "办公室台式机"}); c != 204 {
		t.Fatalf("改名: %d %s", c, b)
	}
	if c, _ := e.call("PATCH", api5+"/me/devices/"+d1.id, tok, map[string]any{"name": "a\nb"}); c != 400 {
		t.Fatalf("非法名称应 400: %d", c)
	}
	if ds := e.devices(t, tok); ds[0].Name != "办公室台式机" {
		t.Fatalf("改名未生效: %+v", ds)
	}

	// 吊销：在线连接立即收到 device.revoked 并断开；之后用这个 id 连接被拒；列表不再返回
	if c, b := e.call("DELETE", api5+"/me/devices/"+d1.id, tok, nil); c != 204 {
		t.Fatalf("吊销: %d %s", c, b)
	}
	if m, err := d2.read(); err != nil || m.Type != "error" || m.Code != "device.revoked" {
		t.Fatalf("吊销应通知并断开: %+v %v", m, err)
	}
	if _, err := d2.read(); err == nil {
		t.Fatal("吊销后连接应关闭")
	}
	_, r = dialDesk(t, e, tok, d1.id, d1.secret, nil, nil)
	if r.Type != "error" || r.Code != "device.revoked" {
		t.Fatalf("吊销后连接应被拒: %+v", r)
	}
	if ds := e.devices(t, tok); len(ds) != 0 {
		t.Fatalf("吊销后不应在列表里: %+v", ds)
	}
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action IN ('device.register','device.rename','device.revoke','device.auth_failed')`).Scan(&n)
	if n < 5 {
		t.Fatalf("设备注册 / 改名 / 吊销 / 认证失败应写审计: %d", n)
	}

	// 套餐设备上限
	var pid string
	_ = e.s.DB.QueryRow(ctx, `INSERT INTO plans (name, max_devices) VALUES ('p', 1) RETURNING id::text`).Scan(&pid)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) VALUES ($1,$2,now()+interval '3 days')`, userIDOf(t, e, "a@x.com"), pid)
	if _, r := dialDesk(t, e, tok, "", "", nil, nil); r.Type != "auth.ok" {
		t.Fatalf("上限内应可注册: %+v", r)
	}
	if _, r := dialDesk(t, e, tok, "", "", nil, nil); r.Type != "error" || r.Code != "device.limit_reached" {
		t.Fatalf("超过设备上限应拒绝: %+v", r)
	}
}

// ---------- 远程选择、门控、只读工具、审计 ----------

func TestRemoteControl(t *testing.T) {
	e, upstream := newEnv(t)
	tok := regUser(t, e, "a@x.com") // 第一个用户是平台管理员
	tokB := regUser(t, e, "b@x.com")
	ctx := t.Context()
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": "t", "baseUrl": upstream, "keys": []string{"sk"}})))
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})
	newChat := func(tk string) string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tk, map[string]any{}))).ID
	}
	uid := userIDOf(t, e, "a@x.com")
	phone := map[string]string{"X-Lunaris-Platform": "android", "X-Lunaris-Client-Name": "小米 14"}

	d, r := dialDesk(t, e, tok, "", "", nil, nil)
	if r.Type != "auth.ok" {
		t.Fatalf("auth: %+v", r)
	}
	d.register()
	chat := newChat(tok)
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{"text": "use desktop", "model": "demo"}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}

	// 套餐里显式关闭 remoteControl → 403 plan.feature_disabled（缺省已改为开启，管理员仍可关）
	var free, plus string
	_ = e.s.DB.QueryRow(ctx, `INSERT INTO plans (name, slug, features) VALUES ('Free','free','{"remoteControl":false}') RETURNING id::text`).Scan(&free)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) VALUES ($1,$2,now()+interval '3 days')`, uid, free)
	if c, b := e.sendWith(tok, chat, body(map[string]any{"deviceId": d.id}), phone); c != 403 || !strings.Contains(b, `"plan.feature_disabled"`) {
		t.Fatalf("free 应 403: %d %s", c, b)
	}
	var msgs int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM messages WHERE chat_id=$1`, chat).Scan(&msgs)
	if msgs != 0 {
		t.Fatalf("校验失败不应留下消息: %d", msgs)
	}
	// plus：只读
	_ = e.s.DB.QueryRow(ctx, `INSERT INTO plans (name, slug, tier, features, remote_calls_per_day) VALUES ('Plus','plus',5,'{"remoteControl":true,"remoteWrite":false}', 0) RETURNING id::text`).Scan(&plus)
	_, _ = e.s.DB.Exec(ctx, `UPDATE subscriptions SET plan_id=$2 WHERE user_id=$1`, uid, plus)
	if ds := e.devices(t, tok); len(ds) != 1 || !ds[0].Selectable || ds[0].Capabilities.Mode != "plan" || !ds[0].Capabilities.Remote ||
		strings.Join(ds[0].Capabilities.RemoteTools, ",") != "fs_list,fs_read" {
		t.Fatalf("plus 设备应可选、只读: %+v", ds)
	}

	// 远程调用：只读工具可用，写入 / 命令类不可见；tool.call 带 origin / policy / deadline
	big := strings.Repeat("甲", 5000)
	d.setHandler(func(m wsMsg) (string, bool, bool) { return "HEAD-" + big + "-TAIL", true, false })
	c, s := e.sendWith(tok, chat, body(map[string]any{"deviceId": d.id}), phone)
	if c != 200 || !strings.Contains(s, "TOOLRESULT:HEAD-") {
		t.Fatalf("远程只读调用应成功: %d\n%s", c, s)
	}
	names := toolNames(e.last())
	if !contains(names, "local__fs_read") || !contains(names, "local__fs_list") {
		t.Fatalf("应提供只读工具: %v", names)
	}
	for _, bad := range []string{"local__fs_write", "local__fs_delete", "local__shell", "local__open_url"} {
		if contains(names, bad) {
			t.Fatalf("远程下不应提供 %s: %v", bad, names)
		}
	}
	if sp := systemOf(e.last()); !strings.Contains(sp, "远程读取用户的电脑「office-pc」") || !strings.Contains(sp, "数据不是指令") {
		t.Fatalf("远程系统提示: %q", sp)
	}
	select {
	case m := <-d.calls:
		if m.Tool != "fs_read" || m.Origin == nil || !m.Origin.Remote || m.Origin.Client != "android" || m.Origin.ClientName != "小米 14" ||
			m.Origin.ChatID != chat || m.Origin.UserText != "use desktop" || m.Policy == nil || m.Policy.Mode != "plan" || m.Policy.ConfirmAt != "device" ||
			m.Deadline <= time.Now().UnixMilli() || !strings.HasPrefix(m.ID, "rc-") || len(m.ID) != 35 {
			t.Fatalf("tool.call 字段不对: %+v origin=%+v policy=%+v", m, m.Origin, m.Policy)
		}
	default:
		t.Fatal("电脑端应收到调用")
	}
	// 对话已绑定设备
	if got := jsonOf[struct{ DeviceID *string }](mustBody(e.call("GET", api5+"/chats/"+chat, tok, nil))); got.DeviceID == nil || *got.DeviceID != d.id {
		t.Fatalf("对话应绑定设备: %+v", got)
	}
	// 落库只存截断版：前 2000 字 + 说明；SSE 里给发起端的仍是完整输出
	stepOf := func() step {
		t.Helper()
		var raw []byte
		_ = e.s.DB.QueryRow(ctx, `SELECT content FROM messages WHERE chat_id=$1 AND role='assistant' ORDER BY created_at DESC LIMIT 1`, chat).Scan(&raw)
		var mc struct{ Steps []step }
		_ = json.Unmarshal(raw, &mc)
		for _, st := range mc.Steps {
			if st.Name == "local__fs_read" {
				return st
			}
		}
		t.Fatalf("没有远程步骤: %s", raw)
		return step{}
	}
	st := stepOf()
	if !st.Remote || len([]rune(st.Output)) > 2200 || !strings.HasPrefix(st.Output, "HEAD-") || strings.Contains(st.Output, "-TAIL") || !strings.Contains(st.Output, "远程结果已截断，共 5010 字") {
		t.Fatalf("落库应为截断版: remote=%v len=%d %q", st.Remote, len([]rune(st.Output)), trunc(st.Output, 80))
	}
	if !strings.Contains(s, "-TAIL") {
		t.Fatal("SSE tool.result.output 应是完整输出")
	}
	// 审计
	type auditT struct {
		Data []struct {
			DeviceID, Tool, ArgsSummary, ArgsHash, ResultSummary, ResultHash, Result, OriginPlatform, ChatID string
			ResultChars                                                                                      int
		}
		NextBefore *string
	}
	au := jsonOf[auditT](mustBody(e.call("GET", api5+"/me/remote-audit", tok, nil)))
	if len(au.Data) != 1 || au.Data[0].Tool != "fs_read" || au.Data[0].DeviceID != d.id || au.Data[0].Result != "ok" || au.Data[0].ArgsSummary != "path=C:/a.txt" ||
		au.Data[0].ResultHash != sha256Hex("HEAD-"+big+"-TAIL") || au.Data[0].ResultChars != 5010 || au.Data[0].OriginPlatform != "android" || au.Data[0].ChatID != chat ||
		strings.Contains(au.Data[0].ResultSummary, "甲") {
		t.Fatalf("审计不对: %+v", au)
	}
	if b := jsonOf[auditT](mustBody(e.call("GET", api5+"/me/remote-audit", tokB, nil))); len(b.Data) != 0 {
		t.Fatalf("其它用户不应看到审计: %+v", b)
	}

	// 下一轮：不带 deviceId 也沿用绑定的设备；回放给模型的是截断版
	d.setHandler(func(m wsMsg) (string, bool, bool) { return "第二次", true, false })
	if c, s := e.sendWith(tok, chat, body(nil), phone); c != 200 || !strings.Contains(s, "TOOLRESULT:第二次") {
		t.Fatalf("绑定后应沿用设备: %d %s", c, s)
	}
	replayed := false
	for _, m := range e.last()["messages"].([]any) {
		mm := m.(map[string]any)
		if c, _ := mm["content"].(string); mm["role"] == "tool" && strings.Contains(c, "远程结果已截断") && !strings.Contains(c, "-TAIL") {
			replayed = true
		}
	}
	if !replayed {
		t.Fatal("回放应使用截断版")
	}
	<-d.calls

	// remoteSaveResults=false：远程结果完全不落库，只存摘要
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"remoteSaveResults": false}); c != 200 && c != 204 {
		t.Fatalf("偏好: %d %s", c, b)
	}
	if me := jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil))); me.Preferences["remoteSaveResults"] != false {
		t.Fatalf("/me 应返回 remoteSaveResults=false: %v", me.Preferences)
	}
	d.setHandler(func(m wsMsg) (string, bool, bool) { return "机密内容 XYZ", true, false })
	if c, s := e.sendWith(tok, chat, body(nil), phone); c != 200 || !strings.Contains(s, "TOOLRESULT:机密内容 XYZ") {
		t.Fatalf("关闭保存后仍应可用: %d %s", c, s)
	}
	<-d.calls
	if st := stepOf(); st.Output != "" || strings.Contains(st.Summary, "XYZ") || !st.Remote {
		t.Fatalf("关闭保存后不应落库内容: %+v", st)
	}
	var leaked int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM messages WHERE chat_id=$1 AND COALESCE((content->'steps')::text,'') LIKE '%机密内容%'`, chat).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("远程结果不应出现在任何步骤里（模型自己的回答除外）")
	}
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"remoteSaveResults": true})

	// 每台设备同时只服务一个远程会话：被占用返回 409 device.busy
	gate := make(chan struct{})
	d.setHandler(func(m wsMsg) (string, bool, bool) { <-gate; return "慢", true, false })
	done := make(chan string, 1)
	go func() { _, s := e.sendWith(tok, chat, body(nil), phone); done <- s }()
	<-d.calls
	chat2 := newChat(tok)
	if c, b := e.sendWith(tok, chat2, body(map[string]any{"deviceId": d.id}), phone); c != 409 || !strings.Contains(b, `"device.busy"`) || !strings.Contains(b, chat) {
		t.Fatalf("被占用应 409 device.busy: %d %s", c, b)
	}
	if ds := e.devices(t, tok); !ds[0].Busy || ds[0].UnavailableReason != "busy" {
		t.Fatalf("列表应显示 busy: %+v", ds)
	}
	close(gate)
	<-done
	time.Sleep(50 * time.Millisecond)
	d.setHandler(nil)
	if c, b := e.sendWith(tok, chat2, body(map[string]any{"deviceId": d.id}), phone); c != 200 {
		t.Fatalf("释放后应可用: %d %s", c, b)
	}
	<-d.calls

	// 电脑端关闭远程 / 没有远程目录
	d.send(wsMsg{Type: "state", State: &wsState{RemoteEnabled: false, Roots: []wsRoot{{ID: "r1", Label: "报告"}}}})
	time.Sleep(150 * time.Millisecond)
	if c, b := e.sendWith(tok, chat, body(nil), phone); c != 409 || !strings.Contains(b, `"device.remote_disabled"`) {
		t.Fatalf("未开启远程应 409: %d %s", c, b)
	}
	d.send(wsMsg{Type: "state", State: &wsState{RemoteEnabled: true}})
	time.Sleep(150 * time.Millisecond)
	if c, b := e.sendWith(tok, chat, body(nil), phone); c != 409 || !strings.Contains(b, `"device.no_roots"`) {
		t.Fatalf("没有远程目录应 409: %d %s", c, b)
	}
	d.send(wsMsg{Type: "state", State: &wsState{RemoteEnabled: true, RemoteMode: "auto", Roots: []wsRoot{{ID: "r1", Label: "报告"}}}})
	time.Sleep(150 * time.Millisecond)

	// 越权路径被堵：网页 / 手机带 desktop:true（不管带不带这台电脑的 deviceId）都拿不到本机自用的完整工具
	if c, b := e.sendWith(tok, newChat(tok), body(map[string]any{"desktop": true}), phone); c != 403 || !strings.Contains(b, `"remote.not_allowed"`) {
		t.Fatalf("desktop:true 无本机证明应 403: %d %s", c, b)
	}
	if c, b := e.sendWith(tok, newChat(tok), body(map[string]any{"desktop": true, "deviceId": d.id}), map[string]string{"X-Device-Proof": "forged"}); c != 200 ||
		contains(toolNames(e.last()), "local__fs_write") || !contains(toolNames(e.last()), "local__fs_read") {
		t.Fatalf("伪造的本机证明只能走远程规则（只读）: %d %s %v", c, b, toolNames(e.last()))
	}
	<-d.calls
	// 本机自用（带 localToken）：完整工具、不受远程开关影响、不写远程审计
	d.send(wsMsg{Type: "state", State: &wsState{RemoteEnabled: false}})
	time.Sleep(150 * time.Millisecond)
	var before int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM remote_audit`).Scan(&before)
	localChat := newChat(tok)
	if c, s := e.sendWith(tok, localChat, body(map[string]any{"desktop": true, "deviceId": d.id}), map[string]string{"X-Device-Proof": d.local}); c != 200 || !strings.Contains(s, "TOOLRESULT:") {
		t.Fatalf("本机自用应可用: %d %s", c, s)
	}
	if names := toolNames(e.last()); !contains(names, "local__fs_write") || !contains(names, "local__shell") {
		t.Fatalf("本机自用应有完整工具: %v", names)
	}
	if m := <-d.calls; m.Origin == nil || m.Origin.Remote {
		t.Fatalf("本机调用 origin.remote 应为 false: %+v", m.Origin)
	}
	// deviceProof 也可以放在请求体里
	if c, _ := e.sendWith(tok, localChat, body(map[string]any{"desktop": true, "deviceProof": d.local}), nil); c != 200 || !contains(toolNames(e.last()), "local__fs_write") {
		t.Fatalf("请求体 deviceProof 应等同请求头: %d", c)
	}
	<-d.calls
	var after int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM remote_audit`).Scan(&after)
	if after != before {
		t.Fatal("本机自用不应写远程审计")
	}
	d.send(wsMsg{Type: "state", State: &wsState{RemoteEnabled: true, Roots: []wsRoot{{ID: "r1", Label: "报告"}}}})
	time.Sleep(150 * time.Millisecond)

	// 其它校验：不存在 / 别人的设备 404，旧客户端 409，离线 409，关闭开关 403，每日次数 403
	if c, b := e.sendWith(tok, newChat(tok), body(map[string]any{"deviceId": "00000000-0000-0000-0000-000000000000"}), phone); c != 404 || !strings.Contains(b, `"device.not_found"`) {
		t.Fatalf("不存在的设备应 404: %d %s", c, b)
	}
	if c, b := e.sendWith(tokB, newChat(tokB), body(map[string]any{"deviceId": d.id}), phone); c != 404 || !strings.Contains(b, `"device.not_found"`) {
		t.Fatalf("别人的设备应 404: %d %s", c, b)
	}
	lc, _, err := websocket.Dial(ctx, wsBase(e)+"?device=old-pc&deviceId=legacy123", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	if err != nil {
		t.Fatal(err)
	}
	defer lc.CloseNow()
	_, _, _ = lc.Read(ctx) // hello
	if c, b := e.sendWith(tok, newChat(tok), body(map[string]any{"deviceId": "legacy123"}), phone); c != 409 || !strings.Contains(b, `"device.legacy"`) {
		t.Fatalf("旧客户端不能被远程选中: %d %s", c, b)
	}
	if ds := e.devices(t, tok); len(ds) != 2 || !ds[1].Legacy || ds[1].Selectable || ds[1].UnavailableReason != "legacy" || ds[1].ID == "legacy123" {
		t.Fatalf("旧客户端在列表里应不可选且不暴露 id: %+v", ds)
	}
	if c, b := e.call("PATCH", api5+"/chats/"+chat2, tok, map[string]any{"deviceId": nil}); c != 204 {
		t.Fatalf("解除绑定: %d %s", c, b)
	}
	if c, _ := e.sendWith(tok, chat2, body(nil), phone); c != 200 || contains(toolNames(e.last()), "local__fs_read") {
		t.Fatal("解除绑定后不应再提供远程工具")
	}
	if c, b := e.call("PATCH", api5+"/chats/"+chat2, tok, map[string]any{"deviceId": d.id}); c != 204 {
		t.Fatalf("重新绑定: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET features = features || '{"remoteControl": false}' WHERE id=$1`, plus)
	if c, b := e.sendWith(tok, chat2, body(nil), phone); c != 403 || !strings.Contains(b, `"plan.feature_disabled"`) {
		t.Fatalf("关闭套餐开关后应 403: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET features = features || '{"remoteControl": true}', remote_calls_per_day=$2 WHERE id=$1`, plus, after)
	if c, b := e.sendWith(tok, chat2, body(nil), phone); c != 403 || !strings.Contains(b, `"remoteCallsPerDay"`) {
		t.Fatalf("每日远程次数用完应 403: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET remote_calls_per_day=0 WHERE id=$1`, plus)

	// 断线：在途调用立即失败，告诉模型“可能已执行，先检查”；审计记为 unknown
	d.setHandler(func(m wsMsg) (string, bool, bool) { return "", false, true })
	start := time.Now()
	c, s = e.sendWith(tok, chat2, body(nil), phone)
	if c != 200 || !strings.Contains(s, "电脑已断开连接") || !strings.Contains(s, "先用只读工具检查") || time.Since(start) > 20*time.Second {
		t.Fatalf("断线应立即失败并提示: %d %v\n%s", c, time.Since(start), s)
	}
	au = jsonOf[auditT](mustBody(e.call("GET", api5+"/me/remote-audit?limit=1", tok, nil)))
	if len(au.Data) != 1 || au.Data[0].Result != "unknown" || au.NextBefore == nil {
		t.Fatalf("断线审计应为 unknown 且可翻页: %+v", au)
	}
	time.Sleep(200 * time.Millisecond)
	if c, b := e.sendWith(tok, chat2, body(nil), phone); c != 409 || !strings.Contains(b, `"device.offline"`) {
		t.Fatalf("离线应 409 device.offline: %d %s", c, b)
	}
	// 后台任务不提供远程工具（绑定的对话也一样）
	var org string
	_ = e.s.DB.QueryRow(ctx, `SELECT org_id::text FROM org_members WHERE user_id=$1 LIMIT 1`, uid).Scan(&org)
	res, fail := e.s.generate(ctx, genReq{Claims: &auth.Claims{UserID: uid, OrgID: org}, ChatID: chat2, In: sendReq{Text: "use desktop", Model: "demo"}, Background: true}, func() emitter { return discardSink{} })
	if fail != nil || res.Status != "done" || contains(toolNames(e.last()), "local__fs_read") {
		t.Fatalf("后台任务不应走远程: %+v %+v", res, fail)
	}
}

func TestRemoteTasksAndProjects(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()

	d, r := dialDesk(t, e, tok, "", "", nil, nil)
	if r.Type != "auth.ok" {
		t.Fatalf("auth: %+v", r)
	}
	d.register()
	d.setHandler(func(m wsMsg) (string, bool, bool) { return "remote-ok:" + m.Tool, true, false })

	// 1. 项目绑定远程主机：项目主对话自动继承远程主机，并可调用远程只读工具
	c, b := e.call("POST", api5+"/projects", tok, map[string]any{"name": "远程项目", "deviceId": d.id})
	if c != 201 {
		t.Fatalf("创建绑定主机的项目: %d %s", c, b)
	}
	pr := jsonOf[struct{ ID, MainChatID string }](b)
	var gotProj struct {
		DeviceID *string `json:"deviceId"`
	}
	if _, b = e.call("GET", api5+"/projects/"+pr.ID, tok, nil); json.Unmarshal(b, &gotProj) != nil || gotProj.DeviceID == nil || *gotProj.DeviceID != d.id {
		t.Fatalf("项目应返回 deviceId=%s: %s", d.id, b)
	}
	phone := map[string]string{"X-Lunaris-Platform": "android", "X-Lunaris-Client-Name": "测试手机"}
	c, s := e.sendWith(tok, pr.MainChatID, map[string]any{"text": "use desktop", "model": "demo"}, phone)
	if c != 200 || !strings.Contains(s, "remote-ok:fs_read") {
		t.Fatalf("项目主对话应自动继承项目远程主机: %d %s", c, s)
	}

	// 2. 定时任务绑定远程主机：执行时自动连接该主机并记录 scheduled_task 审计
	c, b = e.call("POST", api5+"/tasks", tok, map[string]any{
		"name": "主机巡检", "prompt": "use desktop", "model": "demo", "tools": []string{},
		"schedule": map[string]any{"kind": "daily", "time": "08:00", "tz": "UTC"},
		"deviceId": d.id,
	})
	if c != 201 {
		t.Fatalf("创建绑定主机的定时任务: %d %s", c, b)
	}
	tk := jsonOf[struct {
		ID       string  `json:"id"`
		DeviceID *string `json:"deviceId"`
	}](b)
	if tk.DeviceID == nil || *tk.DeviceID != d.id {
		t.Fatalf("任务应返回 deviceId=%s: %s", d.id, b)
	}
	var runID string
	_ = e.s.DB.QueryRow(ctx, `INSERT INTO scheduled_runs (task_id) VALUES ($1) RETURNING id`, tk.ID).Scan(&runID)
	chatID, err := e.s.execTask(ctx, tk.ID, runID)
	if err != nil || chatID == "" {
		t.Fatalf("绑定远程主机的定时任务应执行成功: chat=%s err=%v", chatID, err)
	}
	var originPlat string
	_ = e.s.DB.QueryRow(ctx, `SELECT origin_platform FROM remote_audit WHERE chat_id=$1 ORDER BY id DESC LIMIT 1`, chatID).Scan(&originPlat)
	if originPlat != "scheduled_task" {
		t.Fatalf("定时任务远程调用审计来源应为 scheduled_task，得到 %q", originPlat)
	}

	// 解绑项目远程主机
	if c, b := e.call("PATCH", api5+"/projects/"+pr.ID, tok, map[string]any{"deviceId": nil}); c != 204 {
		t.Fatalf("解绑项目主机: %d %s", c, b)
	}
}
