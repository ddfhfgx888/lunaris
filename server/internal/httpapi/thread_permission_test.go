package httpapi

import "testing"

// 模型派出子线程时只能把权限调低，不能高于用户当前的档位。
func TestThreadPermissionNeverAboveUser(t *testing.T) {
	for _, c := range []struct{ requested, user, want string }{
		{"turbo", "ask", "ask"},
		{"auto", "ask", "ask"},
		{"turbo", "auto", "auto"},
		{" TURBO ", "plan", "plan"},
		{"turbo", "turbo", "turbo"},
		{"plan", "turbo", "plan"},
		{"ask", "auto", "ask"},
		{"", "auto", "auto"},
		{"root", "ask", "ask"},
		{"turbo", "", "ask"},
		{"turbo", "unknown", "ask"},
	} {
		if got := threadPermission(c.requested, c.user); got != c.want {
			t.Errorf("模型要求 %q，用户档位 %q：得到 %q，应为 %q", c.requested, c.user, got, c.want)
		}
	}
}
