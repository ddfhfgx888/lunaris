package httpapi

import (
	"bytes"
	"testing"
)

func TestOrgEnhancements(t *testing.T) {
	e, _, adminTok := m5Setup(t)

	// 注册普通用户 alice、bob、charlie
	reg := func(email string) (string, string, string) {
		code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password123"})
		if code != 201 {
			t.Fatalf("register %s: %d %s", email, code, b)
		}
		tp := jsonOf[struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
		}](b)
		_, mb := e.call("GET", api5+"/me", tp.AccessToken, nil)
		me := jsonOf[struct{ ID string }](mb)
		return me.ID, tp.AccessToken, tp.RefreshToken
	}
	aliceID, aliceTok, aliceRef := reg("alice@org.test")
	bobID, bobTok, bobRef := reg("bob@org.test")
	_, charlieTok, _ := reg("charlie@org.test")
	_ = aliceID

	// 1. 平台设置 org_creation 限制：关闭时普通用户 403，开启上限=1 时第 2 个 409
	if c, b := e.call("PUT", api5+"/platform/settings/org_creation", adminTok, map[string]any{"enabled": false, "maxPerUser": 1}); c != 204 {
		t.Fatalf("put org_creation: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/orgs", aliceTok, map[string]string{"name": "Team A"}); c != 403 {
		t.Fatalf("creation disabled expected 403, got %d", c)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/org_creation", adminTok, map[string]any{"enabled": true, "maxPerUser": 1}); c != 204 {
		t.Fatalf("enable org_creation: %d %s", c, b)
	}
	code, b := e.call("POST", api5+"/orgs", aliceTok, map[string]string{"name": "Alpha", "description": "核心研发团队"})
	if code != 201 {
		t.Fatalf("alice create org: %d %s", code, b)
	}
	orgID := jsonOf[struct{ ID string }](b).ID
	if c, _ := e.call("POST", api5+"/orgs", aliceTok, map[string]string{"name": "Beta"}); c != 409 {
		t.Fatalf("maxPerUser=1 expected 409, got %d", c)
	}

	// Alice 切换到 Alpha
	code, b = e.call("POST", api5+"/auth/switch-org", aliceTok, map[string]string{"refreshToken": aliceRef, "orgId": orgID})
	if code != 200 {
		t.Fatalf("switch org: %d %s", code, b)
	}
	aTeam := jsonOf[struct{ AccessToken, RefreshToken string }](b)
	e.giveTeam(t, orgID, 10, 30)

	// 2. 更新组织资料与策略（含团队提示词、禁止普通成员共享、月度预算）
	allowFalse := false
	code, b = e.call("PATCH", api5+"/console/org", aTeam.AccessToken, map[string]any{
		"name":         "Alpha Labs",
		"description":  "AI 工程团队",
		"announcement": "请遵守团队代码评审规范",
		"settings": map[string]any{
			"systemPrompt":        "回答请简洁并附带风险提示",
			"allowMemberShare":    allowFalse,
			"monthlyBudgetAmount": 250.5,
		},
	})
	if code != 204 {
		t.Fatalf("patch org: %d %s", code, b)
	}
	code, b = e.call("GET", api5+"/orgs/current", aTeam.AccessToken, nil)
	if code != 200 || !bytes.Contains(b, []byte("Alpha Labs")) || !bytes.Contains(b, []byte("请遵守团队代码评审规范")) {
		t.Fatalf("current org: %d %s", code, b)
	}
	code, b = e.call("GET", api5+"/console/org", aTeam.AccessToken, nil)
	if code != 200 || !bytes.Contains(b, []byte("回答请简洁并附带风险提示")) || !bytes.Contains(b, []byte("250.5")) {
		t.Fatalf("console org: %d %s", code, b)
	}

	// 3. 创建并编辑自定义角色
	code, b = e.call("POST", api5+"/console/roles", aTeam.AccessToken, map[string]any{"name": "审计员", "permissions": []string{"audit:read"}})
	if code != 201 {
		t.Fatalf("create role: %d %s", code, b)
	}
	roleID := jsonOf[struct{ ID string }](b).ID
	if c, b := e.call("PATCH", api5+"/console/roles/"+roleID, aTeam.AccessToken, map[string]any{"name": "合规审计员", "permissions": []string{"audit:read", "usage:read"}}); c != 204 {
		t.Fatalf("patch role: %d %s", c, b)
	}

	// 4. 按邮箱邀请 Bob（本人接受后加入），验证 allowMemberShare=false 限制普通成员共享助手
	if c, b := e.call("POST", api5+"/console/members", aTeam.AccessToken, map[string]string{"email": "bob@org.test", "roleId": roleMember}); c != 201 {
		t.Fatalf("direct add bob: %d %s", c, b)
	}
	inv := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api5+"/me/invitations", bobTok, nil)))
	if c, b := e.call("POST", api5+"/me/invitations/"+inv.Data[0].ID+"/accept", bobTok, nil); c != 200 {
		t.Fatalf("bob accept: %d %s", c, b)
	}
	code, b = e.call("POST", api5+"/auth/switch-org", bobTok, map[string]string{"refreshToken": bobRef, "orgId": orgID})
	if code != 200 {
		t.Fatalf("bob switch org: %d %s", code, b)
	}
	bTeam := jsonOf[struct{ AccessToken, RefreshToken string }](b)
	if c, _ := e.call("POST", api5+"/assistants", bTeam.AccessToken, map[string]any{"name": "BobOrg", "visibility": "org"}); c != 403 {
		t.Fatalf("member share restricted expected 403, got %d", c)
	}
	// 所有者可创建组织共享助手，并在资产中心看见与撤回共享
	code, b = e.call("POST", api5+"/assistants", aTeam.AccessToken, map[string]any{"name": "TeamBot", "visibility": "org"})
	if code != 201 {
		t.Fatalf("owner create org assistant: %d %s", code, b)
	}
	asstID := jsonOf[struct{ ID string }](b).ID
	code, b = e.call("GET", api5+"/console/assets", aTeam.AccessToken, nil)
	if code != 200 || !bytes.Contains(b, []byte("TeamBot")) {
		t.Fatalf("console assets: %d %s", code, b)
	}
	if c, b := e.call("DELETE", api5+"/console/assets/assistants/"+asstID, aTeam.AccessToken, nil); c != 204 {
		t.Fatalf("unshare assistant: %d %s", c, b)
	}

	// 5. 多次数邀请链接（maxUses=2，且支持完整 URL 格式解析）
	code, b = e.call("POST", api5+"/console/invitations", aTeam.AccessToken, map[string]any{"roleId": roleID, "days": 7, "maxUses": 2, "note": "校招批量"})
	if code != 201 {
		t.Fatalf("create multi-use invite: %d %s", code, b)
	}
	invTok := jsonOf[struct{ Token string }](b).Token
	if c, b := e.call("POST", api5+"/invitations/accept", charlieTok, map[string]string{"token": "https://old.example.com/?invite=" + invTok}); c != 200 {
		t.Fatalf("charlie accept URL invite: %d %s", c, b)
	}

	// 6. 概览与审计日志
	code, b = e.call("GET", api5+"/console/overview", aTeam.AccessToken, nil)
	if code != 200 || !bytes.Contains(b, []byte(`"membersActive":3`)) {
		t.Fatalf("console overview: %d %s", code, b)
	}
	code, b = e.call("GET", api5+"/console/audit?action=org.", aTeam.AccessToken, nil)
	if code != 200 || !bytes.Contains(b, []byte("org.update")) {
		t.Fatalf("console audit filter: %d %s", code, b)
	}

	// 7. 唯一所有者退出被拒绝 -> 移交所有者给 Bob -> Alice 成功退出 -> Bob 解散组织
	if c, _ := e.call("POST", api5+"/orgs/"+orgID+"/leave", aTeam.AccessToken, nil); c != 409 {
		t.Fatalf("last owner leave expected 409, got %d", c)
	}
	if c, b := e.call("POST", api5+"/console/org/transfer-owner", aTeam.AccessToken, map[string]any{"targetUserId": bobID, "demoteSelf": true, "confirm": true}); c != 204 {
		t.Fatalf("transfer owner: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/orgs/"+orgID+"/leave", aTeam.AccessToken, nil); c != 200 {
		t.Fatalf("alice leave after transfer: %d %s", c, b)
	}
	if c, _ := e.call("DELETE", api5+"/console/org", bTeam.AccessToken, map[string]string{"confirmName": "wrong"}); c != 400 {
		t.Fatalf("delete org mismatch expected 400, got %d", c)
	}
	if c, b := e.call("DELETE", api5+"/console/org", bTeam.AccessToken, map[string]string{"confirmName": "Alpha Labs"}); c != 200 {
		t.Fatalf("bob dissolve org: %d %s", c, b)
	}
}
