package httpapi

import (
	"bufio"
	"context"
	"io"
	"mime"
	"net"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------- 假 SMTP 服务器：捕获邮件 ----------

type fakeSMTP struct {
	addr     string
	mu       sync.Mutex
	mails    []capturedMail
	authSeen []string
	failData int // 前 N 次 DATA 返回 451（测重试）
}

type capturedMail struct {
	To, Subject, Raw string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: ln.Addr().String()}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	rd := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	say("220 fake ESMTP")
	var to string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250-fake")
			say("250-AUTH PLAIN LOGIN")
			say("250 OK")
		case strings.HasPrefix(cmd, "AUTH"):
			f.mu.Lock()
			f.authSeen = append(f.authSeen, strings.TrimSpace(line))
			f.mu.Unlock()
			say("235 ok")
		case strings.HasPrefix(cmd, "MAIL"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT"):
			to = strings.Trim(strings.TrimSpace(line[strings.Index(line, ":")+1:]), "<>")
			say("250 ok")
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			if f.failData > 0 {
				f.failData--
				f.mu.Unlock()
				say("451 try later")
				continue
			}
			subj := ""
			if m, err := mail.ReadMessage(strings.NewReader(b.String())); err == nil {
				subj, _ = new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			}
			f.mails = append(f.mails, capturedMail{To: to, Subject: subj, Raw: b.String()})
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (f *fakeSMTP) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.mails) }

// wait 等到第 n 封（从 1 计）邮件到达并返回它。
func (f *fakeSMTP) wait(t *testing.T, n int) capturedMail {
	t.Helper()
	for i := 0; i < 100; i++ {
		f.mu.Lock()
		if len(f.mails) >= n {
			m := f.mails[n-1]
			f.mu.Unlock()
			return m
		}
		f.mu.Unlock()
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("没有等到第 %d 封邮件（现有 %d 封）", n, f.count())
	return capturedMail{}
}

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

func codeOf(t *testing.T, m capturedMail) string {
	t.Helper()
	c := sixDigits.FindString(m.Subject)
	if c == "" {
		t.Fatalf("邮件标题里没有验证码：%q", m.Subject)
	}
	return c
}

const smtpSecret = "smtp-secret-pw-9f3"

// authSetup：新环境 + 管理员 + 假 SMTP 并启用邮件。
func authSetup(t *testing.T) (*env, string, *fakeSMTP) {
	e, _ := newEnv(t)
	_, _ = e.s.DB.Exec(context.Background(), `TRUNCATE email_codes, oauth_states`)
	old := mailRetryDelays
	mailRetryDelays = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}
	t.Cleanup(func() { mailRetryDelays = old })
	admin := pwRegister(t, e, "admin@x.com", "adminpass1")
	f := newFakeSMTP(t)
	host, port, _ := net.SplitHostPort(f.addr)
	code, b := e.call("PUT", api5+"/platform/auth-settings/email", admin.AccessToken, map[string]any{
		"enabled": true, "host": host, "port": atoiT(port), "encryption": "none", "username": "mailer", "password": smtpSecret,
		"fromName": "Lunaris 团队", "fromAddress": "noreply@example.com"})
	if code != 200 {
		t.Fatalf("保存邮件设置: %d %s", code, b)
	}
	return e, admin.AccessToken, f
}

func atoiT(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func sendCode(e *env, email, purpose string) (int, []byte) {
	return e.call("POST", api5+"/auth/email/code", "", map[string]string{"email": email, "purpose": purpose})
}

// 刷新频率限制：把该邮箱已有验证码的创建时间往前挪，模拟过了 60 秒。
func agedCodes(e *env, email string) {
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE email_codes SET created_at=created_at-interval '2 minutes' WHERE email=$1`, email)
}

func TestEmailSettingsSecretsAndPermissions(t *testing.T) {
	e, admin, f := authSetup(t)
	code, b := e.call("GET", api5+"/platform/auth-settings", admin, nil)
	if code != 200 || strings.Contains(string(b), smtpSecret) || !strings.Contains(string(b), `"passwordSet":true`) {
		t.Fatalf("auth-settings 不应回显密码: %d %s", code, b)
	}
	code, b = e.call("GET", api5+"/platform/settings", admin, nil)
	if code != 200 || strings.Contains(string(b), "passwordEnc") || strings.Contains(string(b), `"email"`) {
		t.Fatalf("通用设置不应包含邮件设置（含加密密钥）: %s", b)
	}
	if code, _ := e.call("PUT", api5+"/platform/settings/email", admin, map[string]any{"enabled": false}); code != 404 {
		t.Fatalf("通用设置接口不能改 email: %d", code)
	}
	// 保存时不传密码 = 保持原值
	host, port, _ := net.SplitHostPort(f.addr)
	code, b = e.call("PUT", api5+"/platform/auth-settings/email", admin, map[string]any{"enabled": true, "host": host, "port": atoiT(port),
		"encryption": "none", "username": "mailer", "fromAddress": "noreply@example.com", "fromName": "Lunaris 团队"})
	if code != 200 || !strings.Contains(string(b), `"passwordSet":true`) {
		t.Fatalf("不传密码应保持: %d %s", code, b)
	}
	// 普通用户无权
	u := pwRegister(t, e, "u@x.com", "password1")
	for _, p := range []string{"/platform/auth-settings"} {
		if code, _ := e.call("GET", api5+p, u.AccessToken, nil); code != 403 {
			t.Errorf("普通用户访问 %s 应 403: %d", p, code)
		}
	}
	if code, _ := e.call("POST", api5+"/platform/auth-settings/email/test", u.AccessToken, map[string]any{}); code != 403 {
		t.Errorf("普通用户发测试邮件应 403: %d", code)
	}
	// 测试邮件
	code, b = e.call("POST", api5+"/platform/auth-settings/email/test", admin, map[string]any{"to": "ops@example.com"})
	if code != 200 {
		t.Fatalf("测试邮件: %d %s", code, b)
	}
	m := f.wait(t, 1)
	if m.To != "ops@example.com" || !strings.Contains(m.Subject, "测试邮件") || !strings.Contains(m.Raw, "Lunaris") {
		t.Errorf("测试邮件内容: %+v", m)
	}
	// bootstrap
	code, b = e.call("GET", api5+"/bootstrap", "", nil)
	if code != 200 || !strings.Contains(string(b), `"emailEnabled":true`) || strings.Contains(string(b), smtpSecret) {
		t.Errorf("bootstrap: %s", b)
	}
	// 审计里没有密码
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%'`, smtpSecret).Scan(&n)
	if n != 0 {
		t.Error("审计不应含 SMTP 密码")
	}
	// 关闭后 bootstrap 视为未启用，验证码接口 503
	_, _ = e.call("PUT", api5+"/platform/auth-settings/email", admin, map[string]any{"enabled": false, "host": host, "port": atoiT(port), "encryption": "none", "fromAddress": "noreply@example.com"})
	if code, b := sendCode(e, "z@x.com", "login"); code != 503 || pwErrCode(b) != "auth.email_disabled" {
		t.Errorf("邮件关闭时应 503: %d %s", code, b)
	}
}

func TestEmailCodeLoginFlow(t *testing.T) {
	e, _, f := authSetup(t)
	ctx := context.Background()
	// 不存在的账号 + 开放注册：验证码登录自动注册
	if code, b := sendCode(e, "new@x.com", "login"); code != 200 {
		t.Fatalf("发码: %d %s", code, b)
	}
	m := f.wait(t, 1)
	c := codeOf(t, m)
	if m.To != "new@x.com" {
		t.Fatalf("收件人: %s", m.To)
	}
	// 入库的是 HMAC，不是明文
	var hash string
	_ = e.s.DB.QueryRow(ctx, `SELECT code_hash FROM email_codes WHERE email='new@x.com'`).Scan(&hash)
	if hash == "" || strings.Contains(hash, c) {
		t.Fatalf("应只存哈希: %q", hash)
	}
	// 60 秒内重发 429
	if code, b := sendCode(e, "new@x.com", "login"); code != 429 || pwErrCode(b) != "auth.code_too_frequent" {
		t.Errorf("频率限制: %d %s", code, b)
	}
	wrong := "000000"
	if c == wrong {
		wrong = "111111"
	}
	if code, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": wrong}); code != 400 || pwErrCode(b) != "auth.code_invalid" {
		t.Errorf("错误验证码: %d %s", code, b)
	}
	code, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "NEW@x.com ", "code": c})
	if code != 200 {
		t.Fatalf("验证码登录: %d %s", code, b)
	}
	tp := jsonOf[tokenPair](b)
	if code, _ := e.call("GET", api5+"/me", tp.AccessToken, nil); code != 200 {
		t.Fatal("新令牌应可用")
	}
	var verified, hasPw bool
	_ = e.s.DB.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL, password_hash<>'' FROM users WHERE email='new@x.com'`).Scan(&verified, &hasPw)
	if !verified || hasPw {
		t.Errorf("自动注册的账号应已验证、无密码: %v %v", verified, hasPw)
	}
	// 一次性
	if code, _ := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": c}); code != 400 {
		t.Errorf("验证码只能用一次: %d", code)
	}
	// 无密码账号不能用密码登录
	if code, _ := pwLogin(e, "new@x.com", ""); code != 401 {
		t.Errorf("无密码账号密码登录应 401: %d", code)
	}

	// 错误 5 次作废
	agedCodes(e, "new@x.com")
	sendCode(e, "new@x.com", "login")
	c2 := codeOf(t, f.wait(t, 2))
	w2 := "000000"
	if c2 == w2 {
		w2 = "111111"
	}
	for i := 0; i < 4; i++ {
		e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": w2})
	}
	if code, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": w2}); pwErrCode(b) != "auth.code_attempts_exceeded" {
		t.Errorf("第 5 次错误应作废: %d %s", code, b)
	}
	if code, _ := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": c2}); code != 400 {
		t.Errorf("作废后正确验证码也不能用: %d", code)
	}

	// 过期
	agedCodes(e, "new@x.com")
	sendCode(e, "new@x.com", "login")
	c3 := codeOf(t, f.wait(t, 3))
	_, _ = e.s.DB.Exec(ctx, `UPDATE email_codes SET expires_at=now()-interval '1 second' WHERE email='new@x.com' AND used_at IS NULL`)
	if code, _ := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "new@x.com", "code": c3}); code != 400 {
		t.Errorf("过期验证码应失败: %d", code)
	}

	// 已有但邮箱未验证的账号：不发码（响应相同）
	pwRegister(t, e, "old@x.com", "password1")
	code, b1 := sendCode(e, "old@x.com", "login")
	code2, b2 := sendCode(e, "ghost-closed@x.com", "reset") // 不存在的邮箱找回密码：同样不发
	if code != 200 || code2 != 200 || string(b1) != string(b2) {
		t.Errorf("响应应一致: %d %s / %d %s", code, b1, code2, b2)
	}
	time.Sleep(300 * time.Millisecond)
	if f.count() != 3 {
		t.Fatalf("未验证邮箱 / 不存在的邮箱不应收到邮件: %d", f.count())
	}
	// 登录后验证邮箱，之后可以验证码登录
	_, old := pwLogin(e, "old@x.com", "password1")
	agedCodes(e, "old@x.com")
	if code, b := e.call("POST", api5+"/me/email/code", old.AccessToken, nil); code != 200 {
		t.Fatalf("发验证邮箱验证码: %d %s", code, b)
	}
	vc := codeOf(t, f.wait(t, 4))
	if code, b := e.call("POST", api5+"/me/email/verify", old.AccessToken, map[string]string{"code": vc}); code != 200 {
		t.Fatalf("验证邮箱: %d %s", code, b)
	}
	agedCodes(e, "old@x.com")
	sendCode(e, "old@x.com", "login")
	lc := codeOf(t, f.wait(t, 5))
	if code, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "old@x.com", "code": lc}); code != 200 {
		t.Fatalf("已验证账号验证码登录: %d %s", code, b)
	}

	// 关闭注册：不存在的邮箱不发码，登录失败
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ('registration','"closed"') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	sendCode(e, "nobody@x.com", "login")
	time.Sleep(300 * time.Millisecond)
	if f.count() != 5 {
		t.Errorf("关闭注册时不应给新邮箱发码: %d", f.count())
	}
	if code, _ := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "nobody@x.com", "code": "123456"}); code != 400 {
		t.Errorf("应失败: %d", code)
	}
	// 审批注册：自动注册后待审核
	_, _ = e.s.DB.Exec(ctx, `UPDATE settings SET value='"approval"' WHERE key='registration'`)
	sendCode(e, "pend@x.com", "login")
	pc := codeOf(t, f.wait(t, 6))
	if code, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "pend@x.com", "code": pc}); code != 202 || pwErrCode(b) != "auth.pending_approval" {
		t.Errorf("审批注册应 202: %d %s", code, b)
	}

	// 审计不含验证码
	var leaked int
	for _, x := range []string{c, c2, c3, vc, lc, pc} {
		var n int
		_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%'`, x).Scan(&n)
		leaked += n
	}
	if leaked != 0 {
		t.Error("审计不应含验证码")
	}
}

func TestRegisterWithEmailVerification(t *testing.T) {
	e, admin, f := authSetup(t)
	host, port, _ := net.SplitHostPort(f.addr)
	if code, b := e.call("PUT", api5+"/platform/auth-settings/email", admin, map[string]any{"enabled": true, "host": host, "port": atoiT(port),
		"encryption": "none", "username": "mailer", "fromAddress": "noreply@example.com", "requireEmailVerification": true}); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	_, b := e.call("GET", api5+"/bootstrap", "", nil)
	if !strings.Contains(string(b), `"requireEmailVerification":true`) {
		t.Fatalf("bootstrap 应带 requireEmailVerification: %s", b)
	}
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "r@x.com", "password": "password1"})
	if code != 400 || pwErrCode(b) != "auth.email_code_required" {
		t.Fatalf("缺验证码应 400: %d %s", code, b)
	}
	sendCode(e, "r@x.com", "register")
	c := codeOf(t, f.wait(t, 1))
	if code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "r@x.com", "password": "password1", "emailCode": "999999x"}); code != 400 {
		t.Fatalf("错误验证码: %d %s", code, b)
	}
	code, b = e.call("POST", api5+"/auth/register", "", map[string]string{"email": "r@x.com", "password": "password1", "emailCode": c})
	if code != 201 {
		t.Fatalf("带验证码注册: %d %s", code, b)
	}
	var v bool
	_ = e.s.DB.QueryRow(context.Background(), `SELECT email_verified_at IS NOT NULL FROM users WHERE email='r@x.com'`).Scan(&v)
	if !v {
		t.Error("应标记已验证")
	}
	// 已注册的邮箱再要注册验证码：不发验证码，改发“已注册”提醒
	agedCodes(e, "r@x.com")
	sendCode(e, "r@x.com", "register")
	m := f.wait(t, 2)
	if sixDigits.MatchString(m.Subject) || !strings.Contains(m.Subject, "已注册") {
		t.Errorf("应为已注册提醒: %q", m.Subject)
	}
	// 邮件关闭后自动视为不要求验证
	_, _ = e.call("PUT", api5+"/platform/auth-settings/email", admin, map[string]any{"enabled": false, "host": host, "port": atoiT(port), "encryption": "none", "fromAddress": "noreply@example.com", "requireEmailVerification": true})
	if code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "r2@x.com", "password": "password1"}); code != 201 {
		t.Errorf("邮件关闭时不要求验证码: %d %s", code, b)
	}
}

func TestMailRetryAndLoginLock(t *testing.T) {
	e, _, f := authSetup(t)
	f.mu.Lock()
	f.failData = 2 // 前两次 451，第三次成功
	f.mu.Unlock()
	sendCode(e, "retry@x.com", "login")
	if m := f.wait(t, 1); m.To != "retry@x.com" {
		t.Fatal(m)
	}
	// 密码登录失败 10 次后锁定（正确密码也 429）
	pwRegister(t, e, "lock@x.com", "password1")
	for i := 0; i < loginFailsPerEmail; i++ {
		pwLogin(e, "lock@x.com", "wrongpass")
	}
	if code, _ := pwLogin(e, "lock@x.com", "password1"); code != 429 {
		t.Errorf("应锁定: %d", code)
	}
}
