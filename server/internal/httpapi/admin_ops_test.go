package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSystemStatus(t *testing.T) {
	e, _, tok := m5Setup(t)
	bak := t.TempDir()
	t.Setenv("LUNARIS_BACKUP_DIR", bak)
	get := func() map[string]any {
		code, b := e.call("GET", api5+"/platform/system", tok, nil)
		if code != 200 {
			t.Fatalf("system: %d %s", code, b)
		}
		return jsonOf[map[string]any](b)
	}
	m := get()
	if db := m["db"].(map[string]any); db["ok"] != true || db["maxConns"].(float64) < 1 {
		t.Errorf("db 状态不对: %v", db)
	}
	if m["version"] != "t" || m["runtime"].(map[string]any)["goroutines"].(float64) < 1 || m["counts"].(map[string]any)["users"].(float64) != 1 {
		t.Errorf("基本信息不对: %v", m)
	}
	if b := m["backup"].(map[string]any); b["configured"] != true || b["error"] == nil {
		t.Errorf("空备份目录应提示没有文件: %v", b)
	}
	if err := os.WriteFile(bak+"/x.dump", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b := get()["backup"].(map[string]any); b["latestFile"] != "x.dump" || b["ageHours"].(float64) > 1 {
		t.Errorf("应读到最新备份: %v", b)
	}
	t.Setenv("LUNARIS_BACKUP_DIR", "")
	if b := get()["backup"].(map[string]any); b["configured"] != false {
		t.Errorf("未配置应如实显示: %v", b)
	}
	// 非管理员不可见
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	_, rb := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
	utok := jsonOf[tokenPair](rb).AccessToken
	if code, _ := e.call("GET", api5+"/platform/system", utok, nil); code != http.StatusForbidden {
		t.Errorf("普通用户应 403: %d", code)
	}
}

func TestAdminUsersAndAudit(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	var rt string
	for _, em := range []string{"alice@x.com", "bob@x.com", "a_b@x.com"} {
		_, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": em, "password": "password1"})
		if em == "bob@x.com" {
			rt = jsonOf[tokenPair](b).RefreshToken
		}
	}
	type page struct {
		Data  []struct{ ID, Email, Status string }
		Total int
	}
	list := func(q string) page {
		code, b := e.call("GET", api5+"/platform/users"+q, tok, nil)
		if code != 200 {
			t.Fatalf("users%s: %d %s", q, code, b)
		}
		return jsonOf[page](b)
	}
	if p := list(""); p.Total != 4 || len(p.Data) != 4 {
		t.Fatalf("总数 = %d", list("").Total)
	}
	if p := list("?q=ALICE"); p.Total != 1 || p.Data[0].Email != "alice@x.com" {
		t.Errorf("搜索不对: %+v", p)
	}
	if p := list("?q=a_b"); p.Total != 1 { // _ 不当通配符
		t.Errorf("下划线应按字面匹配: %+v", p)
	}
	if p := list("?limit=2&offset=2"); len(p.Data) != 2 || p.Total != 4 {
		t.Errorf("分页不对: %+v", p)
	}
	var bob string
	for _, u := range list("?q=bob").Data {
		bob = u.ID
	}
	// CSV
	code, b := e.call("GET", api5+"/platform/users?format=csv", tok, nil)
	if code != 200 || !strings.Contains(string(b), "bob@x.com") || !strings.HasPrefix(string(b), "\xEF\xBB\xBF") {
		t.Errorf("用户 CSV 不对: %d %q", code, b)
	}
	// 强制下线：刷新令牌随即失效
	if code, b := e.call("POST", api5+"/platform/users/"+bob+"/logout", tok, nil); code != 200 || jsonOf[struct{ Revoked int }](b).Revoked < 1 {
		t.Fatalf("强制下线: %d %s", code, b)
	}
	if code, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": rt}); code != http.StatusUnauthorized {
		t.Errorf("下线后刷新应 401: %d", code)
	}
	if code, _ := e.call("POST", api5+"/platform/users/00000000-0000-0000-0000-000000000000/logout", tok, nil); code != 404 {
		t.Errorf("不存在的用户应 404: %d", code)
	}

	// 审计筛选
	type alog struct {
		Data []struct {
			ID     int64
			Actor  string
			Action string
		}
		HasMore bool
	}
	al := func(q string) alog {
		code, b := e.call("GET", api5+"/platform/audit"+q, tok, nil)
		if code != 200 {
			t.Fatalf("audit%s: %d %s", q, code, b)
		}
		return jsonOf[alog](b)
	}
	if l := al("?action=logout_all"); len(l.Data) != 1 || l.Data[0].Actor != "a@x.com" {
		t.Errorf("按动作筛选: %+v", l)
	}
	if l := al("?actor=nobody"); len(l.Data) != 0 {
		t.Errorf("按操作者筛选: %+v", l)
	}
	today := time.Now().Format("2006-01-02")
	all := al("?from=" + today + "&to=" + today)
	if len(all.Data) == 0 {
		t.Errorf("今天的日期范围应有记录")
	}
	if l := al("?to=2001-01-01"); len(l.Data) != 0 {
		t.Errorf("过去的日期范围应为空: %+v", l)
	}
	if code, _ := e.call("GET", api5+"/platform/audit?from=bad", tok, nil); code != 400 {
		t.Errorf("坏日期应 400: %d", code)
	}
	if len(all.Data) >= 2 {
		if l := al("?before=" + strconv.FormatInt(all.Data[0].ID, 10)); len(l.Data) != len(al("").Data)-1 {
			t.Errorf("before 翻页不对")
		}
	}
	code, b = e.call("GET", api5+"/platform/audit?format=csv&action=logout_all", tok, nil)
	if code != 200 || !strings.Contains(string(b), "user.logout_all") {
		t.Errorf("审计 CSV: %d %q", code, b)
	}
	// 用量导出
	code, b = e.call("GET", api5+"/platform/usage/export?days=7", tok, nil)
	if code != 200 || !strings.Contains(string(b), "模型") {
		t.Errorf("用量 CSV: %d %q", code, b)
	}
	if code, _ := e.call("GET", api5+"/platform/usage/export?days=0", tok, nil); code != 400 {
		t.Errorf("days=0 应 400: %d", code)
	}
}

func TestPlatformOrgManage(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	_, rb := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "own@x.com", "password": "password1"})
	owner := jsonOf[tokenPair](rb)
	code, b := e.call("POST", api5+"/platform/orgs", tok, map[string]string{"name": "Acme", "ownerEmail": "own@x.com"})
	if code != 201 {
		t.Fatalf("创建组织: %d %s", code, b)
	}
	oid := jsonOf[struct{ ID string }](b).ID
	// 所有者切到团队组织
	code, b = e.call("POST", api5+"/auth/switch-org", owner.AccessToken, map[string]string{"refreshToken": owner.RefreshToken, "orgId": oid})
	if code != 200 {
		t.Fatalf("切换组织: %d %s", code, b)
	}
	otp := jsonOf[tokenPair](b)
	if code, _ := e.call("GET", api5+"/console/members", otp.AccessToken, nil); code != 200 {
		t.Fatalf("组织控制台应可用: %d", code)
	}

	code, b = e.call("GET", api5+"/platform/orgs/"+oid, tok, nil)
	d := jsonOf[struct {
		Name    string
		Status  string
		Members []struct{ Email, Role string }
	}](b)
	if code != 200 || d.Name != "Acme" || len(d.Members) != 1 || d.Members[0].Email != "own@x.com" {
		t.Fatalf("详情不对: %d %s", code, b)
	}

	// 暂停：控制台权限立刻失效，切换到该组织被拒，列表里也不再出现
	if code, _ := e.call("PATCH", api5+"/platform/orgs/"+oid, tok, map[string]string{"status": "suspended"}); code != 204 {
		t.Fatalf("暂停: %d", code)
	}
	if code, _ := e.call("GET", api5+"/console/members", otp.AccessToken, nil); code != http.StatusForbidden {
		t.Errorf("暂停后控制台应 403: %d", code)
	}
	if code, _ := e.call("POST", api5+"/auth/switch-org", owner.AccessToken, map[string]string{"refreshToken": otp.RefreshToken, "orgId": oid}); code != http.StatusForbidden {
		t.Errorf("暂停后不能切换到该组织: %d", code)
	}
	if code, _ := e.call("PATCH", api5+"/platform/orgs/"+oid, tok, map[string]string{"status": "bogus"}); code != 400 {
		t.Errorf("非法状态应 400: %d", code)
	}
	// 刷新令牌时回落到个人组织，而不是被暂停的组织
	code, b = e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": otp.RefreshToken})
	if code != 200 {
		t.Fatalf("刷新: %d %s", code, b)
	}
	if org := tokenOrg(t, jsonOf[tokenPair](b).AccessToken); org == oid || org == "" {
		t.Errorf("刷新后不应仍在暂停的组织里: %q", org)
	}

	// 恢复 + 改名
	if code, _ := e.call("PATCH", api5+"/platform/orgs/"+oid, tok, map[string]string{"status": "active", "name": "Acme2"}); code != 204 {
		t.Fatalf("恢复: %d", code)
	}
	if code, _ := e.call("POST", api5+"/auth/switch-org", owner.AccessToken, map[string]string{"refreshToken": jsonOf[tokenPair](b).RefreshToken, "orgId": oid}); code != 200 {
		t.Errorf("恢复后应能切换: %d", code)
	}

	// 删除；个人组织不可删
	var personal string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM organizations WHERE type='personal' LIMIT 1`).Scan(&personal)
	if code, _ := e.call("DELETE", api5+"/platform/orgs/"+personal, tok, nil); code != 404 {
		t.Errorf("个人组织不可删: %d", code)
	}
	if code, _ := e.call("DELETE", api5+"/platform/orgs/"+oid, tok, nil); code != 204 {
		t.Fatalf("删除: %d", code)
	}
	if code, _ := e.call("GET", api5+"/platform/orgs/"+oid, tok, nil); code != 404 {
		t.Errorf("删除后应 404: %d", code)
	}
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action IN ('org.platform_update','org.delete') AND target_id=$1`, oid).Scan(&n)
	if n != 3 {
		t.Errorf("暂停、恢复、删除都应留审计，实际 %d 条", n)
	}
}

// tokenOrg 读访问令牌里的当前组织（只解码载荷，不验签）。
func tokenOrg(t *testing.T, tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("令牌格式不对")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	return jsonOf[struct{ Org string }](raw).Org
}
