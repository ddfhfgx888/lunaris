package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func pwRegister(t *testing.T, e *env, email, pw string) tokenPair {
	t.Helper()
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": pw})
	if code != 201 {
		t.Fatalf("register %s: %d %s", email, code, b)
	}
	return jsonOf[tokenPair](b)
}

func pwLogin(e *env, email, pw string) (int, tokenPair) {
	code, b := e.call("POST", api5+"/auth/login", "", map[string]string{"email": email, "password": pw})
	if code != 200 {
		return code, tokenPair{}
	}
	return code, jsonOf[tokenPair](b)
}

func pwErrCode(b []byte) string { return jsonOf[apiError](b).Code }

func TestChangePassword(t *testing.T) {
	e, _, _ := m5Setup(t)
	u := pwRegister(t, e, "u@x.com", "password1")
	// 另一台设备
	_, dev2 := pwLogin(e, "u@x.com", "password1")
	if code, _ := e.call("GET", api5+"/me", dev2.AccessToken, nil); code != 200 {
		t.Fatalf("设备2 /me: %d", code)
	}

	// 旧密码错误
	code, b := e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "wrongwrong", "newPassword": "newpassword1"})
	if code != 401 || pwErrCode(b) != "auth.invalid_password" {
		t.Errorf("旧密码错误应 401: %d %s", code, b)
	}
	// 弱密码
	code, b = e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "password1", "newPassword": "short"})
	if code != 400 || pwErrCode(b) != "auth.weak_password" {
		t.Errorf("弱密码应 400: %d %s", code, b)
	}
	// 新旧相同
	code, b = e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "password1", "newPassword": "password1"})
	if code != 400 || pwErrCode(b) != "auth.same_password" {
		t.Errorf("新旧相同应 400: %d %s", code, b)
	}
	// 失败不应改变任何状态
	if code, _ := e.call("GET", api5+"/me", u.AccessToken, nil); code != 200 {
		t.Errorf("失败后旧令牌应仍可用: %d", code)
	}

	// 成功
	code, b = e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "password1", "newPassword": "newpassword1"})
	if code != 200 {
		t.Fatalf("改密: %d %s", code, b)
	}
	np := jsonOf[tokenPair](b)
	if np.AccessToken == "" || np.RefreshToken == "" || np.MustChangePassword {
		t.Fatalf("应返回新令牌: %s", b)
	}
	if strings.Contains(string(b), "newpassword1") {
		t.Error("响应不应包含密码")
	}
	// 旧访问令牌（当前设备与其它设备）失效
	for name, tok := range map[string]string{"当前设备旧令牌": u.AccessToken, "其它设备": dev2.AccessToken} {
		if code, _ := e.call("GET", api5+"/me", tok, nil); code != 401 {
			t.Errorf("%s应失效: %d", name, code)
		}
	}
	// 旧刷新令牌失效
	if code, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": dev2.RefreshToken}); code != 401 {
		t.Errorf("其它设备刷新令牌应失效: %d", code)
	}
	if code, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": u.RefreshToken}); code != 401 {
		t.Errorf("旧刷新令牌应失效: %d", code)
	}
	// 新令牌可用，新刷新令牌可用
	if code, _ := e.call("GET", api5+"/me", np.AccessToken, nil); code != 200 {
		t.Errorf("新令牌应可用: %d", code)
	}
	code, b = e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": np.RefreshToken})
	if code != 200 {
		t.Fatalf("新刷新令牌: %d %s", code, b)
	}
	if code, _ := e.call("GET", api5+"/me", jsonOf[tokenPair](b).AccessToken, nil); code != 200 {
		t.Errorf("刷新后的令牌应可用")
	}
	// 旧密码不能登录，新密码可以
	if c, _ := pwLogin(e, "u@x.com", "password1"); c != 401 {
		t.Errorf("旧密码不应能登录: %d", c)
	}
	if c, _ := pwLogin(e, "u@x.com", "newpassword1"); c != 200 {
		t.Errorf("新密码应能登录: %d", c)
	}

	// 审计：有记录且不含密码
	var n, leaks int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='user.password_change'`).Scan(&n)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text ~ 'password1'`).Scan(&leaks)
	if n != 1 || leaks != 0 {
		t.Errorf("审计 n=%d leaks=%d", n, leaks)
	}
}

func TestChangePasswordRateLimit(t *testing.T) {
	e, _, _ := m5Setup(t)
	u := pwRegister(t, e, "rl@x.com", "password1")
	for i := 0; i < 5; i++ {
		if code, _ := e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "nope-nope", "newPassword": "newpassword1"}); code != 401 {
			t.Fatalf("第 %d 次应 401: %d", i+1, code)
		}
	}
	code, b := e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "password1", "newPassword": "newpassword1"})
	if code != 429 || pwErrCode(b) != "auth.rate_limited" {
		t.Errorf("第 6 次应 429（即使密码正确）: %d %s", code, b)
	}
}

func TestAdminResetPassword(t *testing.T) {
	e, _, adminTok := m5Setup(t)
	u := pwRegister(t, e, "u@x.com", "password1")
	other := pwRegister(t, e, "o@x.com", "password1")
	var uid, adminID string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE email='u@x.com'`).Scan(&uid)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE email='a@x.com'`).Scan(&adminID)
	path := api5 + "/platform/users/" + uid + "/reset-password"

	// 普通用户无权；管理员不能重置自己
	if code, _ := e.call("POST", path, other.AccessToken, nil); code != http.StatusForbidden {
		t.Errorf("普通用户应 403: %d", code)
	}
	if code, b := e.call("POST", api5+"/platform/users/"+adminID+"/reset-password", adminTok, nil); code != 400 || pwErrCode(b) != "user.reset_self" {
		t.Errorf("重置自己应拒绝: %d %s", code, b)
	}
	if code, _ := e.call("POST", api5+"/platform/users/00000000-0000-0000-0000-00000000dead/reset-password", adminTok, nil); code != 404 {
		t.Errorf("不存在的用户应 404: %d", code)
	}
	// 指定的弱密码被拒
	if code, b := e.call("POST", path, adminTok, map[string]string{"password": "abc"}); code != 400 || pwErrCode(b) != "auth.weak_password" {
		t.Errorf("弱密码应 400: %d %s", code, b)
	}

	// 生成临时密码
	code, b := e.call("POST", path, adminTok, nil)
	if code != 200 {
		t.Fatalf("reset: %d %s", code, b)
	}
	res := jsonOf[struct {
		Password           string
		MustChangePassword bool
		Revoked            int
	}](b)
	if len(res.Password) != 16 || !res.MustChangePassword || res.Revoked < 1 {
		t.Fatalf("响应不对: %s", b)
	}
	temp := res.Password
	// 旧令牌/旧密码失效
	if code, _ := e.call("GET", api5+"/me", u.AccessToken, nil); code != 401 {
		t.Errorf("旧令牌应失效: %d", code)
	}
	if code, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": u.RefreshToken}); code != 401 {
		t.Errorf("旧刷新令牌应失效: %d", code)
	}
	if c, _ := pwLogin(e, "u@x.com", "password1"); c != 401 {
		t.Errorf("旧密码不应能登录: %d", c)
	}
	// 临时密码登录：带 mustChangePassword，其它接口 403，/me 与改密放行
	c, tp := pwLogin(e, "u@x.com", temp)
	if c != 200 || !tp.MustChangePassword {
		t.Fatalf("临时密码登录: %d %+v", c, tp)
	}
	for _, p := range []string{"/models", "/memories", "/projects"} {
		if code, b := e.call("GET", api5+p, tp.AccessToken, nil); code != 403 || pwErrCode(b) != "auth.password_change_required" {
			t.Errorf("%s 应 403 password_change_required: %d %s", p, code, b)
		}
	}
	if code, _ := e.call("GET", api5+"/me", tp.AccessToken, nil); code != 200 {
		t.Errorf("/me 应放行: %d", code)
	}
	// 刷新后仍处于强制改密
	_, b = e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": tp.RefreshToken})
	if !jsonOf[tokenPair](b).MustChangePassword {
		t.Errorf("刷新响应应带 mustChangePassword: %s", b)
	}
	// 改完恢复
	code, b = e.call("POST", api5+"/me/password", tp.AccessToken, map[string]string{"oldPassword": temp, "newPassword": "brandnew-pass1"})
	if code != 200 {
		t.Fatalf("强制改密: %d %s", code, b)
	}
	np := jsonOf[tokenPair](b)
	if code, _ := e.call("GET", api5+"/models", np.AccessToken, nil); code != 200 {
		t.Errorf("改密后应恢复访问: %d", code)
	}
	if c, tp2 := pwLogin(e, "u@x.com", "brandnew-pass1"); c != 200 || tp2.MustChangePassword {
		t.Errorf("新密码登录: %d %+v", c, tp2)
	}

	// 管理员指定密码：不回显
	code, b = e.call("POST", path, adminTok, map[string]string{"password": "admin-chosen-1"})
	if code != 200 {
		t.Fatalf("指定密码: %d %s", code, b)
	}
	if strings.Contains(string(b), "admin-chosen-1") {
		t.Errorf("指定密码不应回显: %s", b)
	}
	if c, tp3 := pwLogin(e, "u@x.com", "admin-chosen-1"); c != 200 || !tp3.MustChangePassword {
		t.Errorf("指定密码登录: %d %+v", c, tp3)
	}

	// 审计：有两条记录且不含任何密码
	var n, leaks int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='user.password_reset' AND target_id=$1`, uid).Scan(&n)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%' OR detail::text LIKE '%admin-chosen%' OR detail::text LIKE '%brandnew%'`, temp).Scan(&leaks)
	if n != 2 || leaks != 0 {
		t.Errorf("审计 n=%d leaks=%d", n, leaks)
	}
}

func TestMeReportsMustChange(t *testing.T) {
	e, _, adminTok := m5Setup(t)
	pwRegister(t, e, "m@x.com", "password1")
	var uid string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE email='m@x.com'`).Scan(&uid)
	_, b := e.call("POST", api5+"/platform/users/"+uid+"/reset-password", adminTok, map[string]string{"password": "temp-pass-1"})
	if len(b) == 0 {
		t.Fatal("reset failed")
	}
	_, tp := pwLogin(e, "m@x.com", "temp-pass-1")
	_, mb := e.call("GET", api5+"/me", tp.AccessToken, nil)
	if !jsonOf[struct{ MustChangePassword bool }](mb).MustChangePassword {
		t.Errorf("/me 应带 mustChangePassword: %s", mb)
	}
}
