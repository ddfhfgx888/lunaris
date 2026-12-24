package httpapi

import (
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

func TestSupportTokenIsolation(t *testing.T) {
	signer := auth.NewSigner([]byte("0123456789abcdef0123456789abcdef"))

	userTok, err := signer.Sign(auth.Claims{UserID: "u-1", OrgID: "o-1", PlatformRole: "admin", TokenVersion: 1})
	if err != nil {
		t.Fatalf("sign user: %v", err)
	}
	if _, err := signer.ParseSupport(userTok); err == nil {
		t.Fatal("user token MUST NOT be accepted as support agent token")
	}

	supTok, err := signer.SignSupport(auth.SupportClaims{AgentID: "a-1", Username: "kf01", TokenVersion: 1})
	if err != nil {
		t.Fatalf("sign support: %v", err)
	}
	if _, err := signer.Parse(supTok); err == nil {
		t.Fatal("support agent token MUST NOT be accepted as user/admin token")
	}
	parsed, err := signer.ParseSupport(supTok)
	if err != nil || parsed.AgentID != "a-1" || parsed.Username != "kf01" || parsed.Kind != "support_agent" {
		t.Fatalf("unexpected parsed support claims: %+v err=%v", parsed, err)
	}
}

func TestSupportPermissionsAndTransferKeywords(t *testing.T) {
	got := sanitizeSupportPerms([]string{"ticket:reply", "user:reset_limits", "invalid:perm", "ticket:reply"})
	if len(got) != 2 || got[0] != "ticket:reply" || got[1] != "user:reset_limits" {
		t.Fatalf("unexpected sanitized perms: %v", got)
	}
	if !wantsHumanTransfer("帮我转人工客服谢谢") || !wantsHumanTransfer("I need a live agent") {
		t.Fatal("expected human transfer keywords to match")
	}
	if wantsHumanTransfer("请问 Pro 套餐 5 小时限额是多少") {
		t.Fatal("normal question should not trigger human transfer keyword")
	}

	// 验证未登录访客不暴露个人账号读写工具，但始终保留系统查询与转人工
	cfg := defaultSupportSettings()
	guestTools := buildSupportTools(cfg, false)
	for _, td := range guestTools {
		if td.Name == "get_user_account_summary" || td.Name == "toggle_extra_usage" || td.Name == "sync_my_pending_order" {
			t.Fatalf("guest should not have user-scoped tool %s", td.Name)
		}
	}
	userTools := buildSupportTools(cfg, true)
	if len(userTools) < 6 {
		t.Fatalf("expected >= 6 tools for authenticated user, got %d", len(userTools))
	}
}
