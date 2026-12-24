package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestForgotAndResetPassword(t *testing.T) {
	e, _, f := authSetup(t)
	ctx := context.Background()
	u := pwRegister(t, e, "u@x.com", "password1")
	_, dev2 := pwLogin(e, "u@x.com", "password1")

	// 防枚举：存在与不存在的邮箱响应完全一样；不存在的不发信
	c1, b1 := e.call("POST", api5+"/auth/password/forgot", "", map[string]string{"email": "nobody@x.com"})
	c2, b2 := e.call("POST", api5+"/auth/password/forgot", "", map[string]string{"email": "u@x.com"})
	if c1 != 200 || c2 != 200 || string(b1) != string(b2) {
		t.Fatalf("响应应一致: %d %s / %d %s", c1, b1, c2, b2)
	}
	m := f.wait(t, 1)
	time.Sleep(200 * time.Millisecond)
	if f.count() != 1 || m.To != "u@x.com" || !strings.Contains(m.Subject, "重置密码") {
		t.Fatalf("只应给存在的账号发重置邮件: %d %+v", f.count(), m)
	}
	code := codeOf(t, m)

	// 弱密码：不消耗验证码
	if c, b := e.call("POST", api5+"/auth/password/reset", "", map[string]string{"email": "u@x.com", "code": code, "newPassword": "short"}); c != 400 || pwErrCode(b) != "auth.weak_password" {
		t.Fatalf("弱密码: %d %s", c, b)
	}
	// 错误验证码
	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}
	if c, b := e.call("POST", api5+"/auth/password/reset", "", map[string]string{"email": "u@x.com", "code": wrong, "newPassword": "newpassword9"}); c != 400 || pwErrCode(b) != "auth.code_invalid" {
		t.Fatalf("错误验证码: %d %s", c, b)
	}
	// 其它用途的验证码不能用来重置
	c, b := e.call("POST", api5+"/auth/password/reset", "", map[string]string{"email": "u@x.com", "code": code, "newPassword": "newpassword9"})
	if c != 200 {
		t.Fatalf("重置: %d %s", c, b)
	}
	if strings.Contains(string(b), "newpassword9") {
		t.Error("响应不应含密码")
	}
	// 所有会话失效
	for name, tok := range map[string]string{"设备1": u.AccessToken, "设备2": dev2.AccessToken} {
		if c, _ := e.call("GET", api5+"/me", tok, nil); c != 401 {
			t.Errorf("%s 旧访问令牌应失效: %d", name, c)
		}
	}
	if c, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": dev2.RefreshToken}); c != 401 {
		t.Errorf("旧刷新令牌应失效: %d", c)
	}
	if c, _ := pwLogin(e, "u@x.com", "password1"); c != 401 {
		t.Error("旧密码不应再能登录")
	}
	if c, _ := pwLogin(e, "u@x.com", "newpassword9"); c != 200 {
		t.Error("新密码应能登录")
	}
	// 验证码一次性
	if c, _ := e.call("POST", api5+"/auth/password/reset", "", map[string]string{"email": "u@x.com", "code": code, "newPassword": "another-pass1"}); c != 400 {
		t.Errorf("验证码只能用一次: %d", c)
	}
	// 邮箱已验证、审计有记录且不含密码 / 验证码
	var verified bool
	_ = e.s.DB.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL FROM users WHERE email='u@x.com'`).Scan(&verified)
	if !verified {
		t.Error("重置后应视为已验证邮箱")
	}
	var n, leak int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='user.password_reset_email'`).Scan(&n)
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%newpassword9%' OR detail::text LIKE '%'||$1||'%'`, code).Scan(&leak)
	if n != 1 || leak != 0 {
		t.Errorf("审计: n=%d leak=%d", n, leak)
	}

	// 管理员强制改密状态下，找回密码会清除强制标记（与管理员重置并存）
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET must_change_password=true WHERE email='u@x.com'`)
	agedCodes(e, "u@x.com")
	e.call("POST", api5+"/auth/password/forgot", "", map[string]string{"email": "u@x.com"})
	code2 := codeOf(t, f.wait(t, 2))
	if c, b := e.call("POST", api5+"/auth/password/reset", "", map[string]string{"email": "u@x.com", "code": code2, "newPassword": "newpassword10"}); c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	_, tp := pwLogin(e, "u@x.com", "newpassword10")
	if tp.MustChangePassword {
		t.Error("找回密码后不应再要求强制改密")
	}

	// 无密码账号（验证码登录自动注册的）可以不填旧密码直接设置密码
	sendCode(e, "nopw@x.com", "login")
	lc := codeOf(t, f.wait(t, 3))
	_, b = e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "nopw@x.com", "code": lc})
	np := jsonOf[tokenPair](b)
	if c, b := e.call("POST", api5+"/me/password", np.AccessToken, map[string]string{"newPassword": "firstpass1"}); c != 200 {
		t.Fatalf("无密码账号设置密码: %d %s", c, b)
	}
	if c, _ := pwLogin(e, "nopw@x.com", "firstpass1"); c != 200 {
		t.Error("设置后应能用密码登录")
	}
	// 有密码的账号仍必须提供旧密码
	_, tp = pwLogin(e, "nopw@x.com", "firstpass1")
	if c, _ := e.call("POST", api5+"/me/password", tp.AccessToken, map[string]string{"newPassword": "secondpass1"}); c != 400 {
		t.Errorf("有密码时必须带旧密码: %d", c)
	}
}
