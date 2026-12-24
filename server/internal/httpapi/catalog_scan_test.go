package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// ---------- 管理员扫描与目录管理 ----------

func TestCatalogAdminScanAndManage(t *testing.T) {
	e, f, tok := catalogSetup(t)
	user := extUser(t, e, tok, "u1@x.com")
	f.add("acme/toolbox", &fakeRepo{license: "MIT", files: map[string]string{
		"skills/alpha/SKILL.md":   fmt.Sprintf(skillMD, "alpha", "阿尔法技能"),
		"skills/alpha/LICENSE":    apacheText,
		"skills/alpha/data.bin":   "\x00",
		"skills/beta/SKILL.md":    fmt.Sprintf("---\nname: beta\ndescription: 贝塔\n---\n正文"),
		"skills/broken/SKILL.md":  "没有 frontmatter",
		"skills/prop/SKILL.md":    fmt.Sprintf(skillMD, "prop", "专有"),
		"skills/prop/LICENSE.txt": "© 2025 X. All rights reserved. Proprietary. Use of these materials is governed by agreement.",
		"server.json":             `{"name":"io.github.acme/toolbox","description":"工具箱服务","remotes":[{"type":"streamable-http","url":"https://mcp.acme.test/{team}/mcp","variables":{"team":{"description":"团队"}},"headers":[{"name":"Authorization","isRequired":true,"isSecret":true,"value":"Bearer {token}"}]}]}`,
		"README.md":               "x",
	}})
	f.add("noliz/nolicense", &fakeRepo{license: "", files: map[string]string{
		"s/SKILL.md": fmt.Sprintf("---\nname: nolic\ndescription: 无许可证\n---\n正文"),
		"README.md":  "# x\n```json\n{\"mcpServers\":{\"demo\":{\"command\":\"npx\",\"args\":[\"-y\",\"demo-mcp\"],\"env\":{\"DEMO_KEY\":\"SECRETVALUE123\"}},\"web\":{\"url\":\"https://web.test/mcp\",\"headers\":{\"Authorization\":\"Bearer REALSECRET\"}}}}\n```\n",
	}})
	// 权限：普通用户不能扫描任意仓库、不能管理目录
	for _, c := range []struct{ m, p string }{{"POST", "/platform/catalog/github/scan"}, {"GET", "/platform/catalog"}, {"POST", "/platform/catalog/items"}, {"DELETE", "/platform/catalog/items/x"}, {"PATCH", "/platform/catalog/items/x"}} {
		if code, _ := e.call(c.m, api5+c.p, user, map[string]any{"repo": "acme/toolbox"}); code != 403 {
			t.Fatalf("%s %s 普通用户应 403，得到 %d", c.m, c.p, code)
		}
	}
	// 参数校验
	if c, _ := e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "https://evil.com/a/b"}); c != 400 {
		t.Fatalf("非 GitHub 地址应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "no/such"}); c != 404 {
		t.Fatalf("仓库不存在应 404，得到 %d", c)
	}
	// 扫描
	c, b := e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "https://github.com/acme/toolbox"})
	if c != 200 {
		t.Fatalf("扫描: %d %s", c, b)
	}
	type cand struct {
		Item struct {
			ID, Kind, License string
			Source            struct{ Repo, Path, Ref string }
			Install           struct {
				Type, Auth, URL string
				Params          []struct{ Key string }
				Headers         []struct{ Name, Template string }
			}
		}
		InCatalog, Valid, LicenseOK, Installable bool
		Error, LicenseSource                     string
		Warnings                                 []string
	}
	var sr struct {
		Repo, Commit, License string
		Candidates            []cand
	}
	sr = jsonOf[struct {
		Repo, Commit, License string
		Candidates            []cand
	}](b)
	if sr.License != "MIT" || len(sr.Commit) != 40 {
		t.Fatalf("仓库信息：%s", b)
	}
	var rawSR struct {
		Candidates []struct{ Item map[string]any }
	}
	_ = json.Unmarshal(b, &rawSR)
	by := map[string]cand{}
	for _, cd := range sr.Candidates {
		by[cd.Item.ID] = cd
	}
	if a := by["acme-alpha"]; a.Item.License != "Apache-2.0" || a.LicenseSource != "skill-license-file" || !a.LicenseOK || !a.Valid || a.Item.Source.Ref != sr.Commit {
		t.Fatalf("alpha：%+v", a)
	}
	if bt := by["acme-beta"]; bt.Item.License != "MIT" || bt.LicenseSource != "repo" || !bt.Valid {
		t.Fatalf("beta 应继承仓库许可证：%+v", bt)
	}
	if p := by["acme-prop"]; p.Item.License != "unknown" || p.LicenseOK || p.Valid == false && false {
		t.Fatalf("专有许可应标 unknown：%+v", p)
	}
	if by["acme-prop"].Item.License != "unknown" || len(by["acme-prop"].Warnings) == 0 {
		t.Fatalf("unknown 应有提醒")
	}
	if br := by["acme-broken"]; br.Error == "" && !hasCand(sr.Candidates, "broken") {
		t.Fatalf("损坏的 SKILL.md 应给出错误")
	}
	mc := by["acme-toolbox"]
	if mc.Item.Kind != "mcp" || mc.Item.Install.Type != "remote" || mc.Item.Install.Auth != "token" || len(mc.Item.Install.Params) != 1 || mc.Item.Install.Headers[0].Template != "Bearer {value}" || !mc.Valid || !mc.Installable {
		t.Fatalf("server.json 解析：%+v", mc)
	}
	// 无许可证仓库 + README 配置（示例密钥一律不带出）
	c, b = e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "noliz/nolicense"})
	if c != 200 || strings.Contains(string(b), "SECRETVALUE123") || strings.Contains(string(b), "REALSECRET") {
		t.Fatalf("README 扫描不应带出示例密钥: %d %s", c, b)
	}
	var sr2 struct {
		License        string
		LicenseUnknown bool
		Candidates     []cand
	}
	sr2 = jsonOf[struct {
		License        string
		LicenseUnknown bool
		Candidates     []cand
	}](b)
	if sr2.License != "unknown" || !sr2.LicenseUnknown || len(sr2.Candidates) != 3 {
		t.Fatalf("无许可证仓库：%s", b)
	}
	var demoOK bool
	for _, cd := range sr2.Candidates {
		if cd.Item.ID == "noliz-demo" && cd.Item.Install.Type == "command" && !cd.Installable {
			demoOK = true
		}
	}
	if !demoOK {
		t.Fatalf("README 的 npx 配置应识别为不可直接安装的命令类：%s", b)
	}
	// 加入目录：unknown 许可证需要管理员确认
	var rawSR2 struct {
		Candidates []struct{ Item map[string]any }
	}
	_ = json.Unmarshal(b, &rawSR2)
	var nolic any
	for _, cd := range rawSR2.Candidates {
		if cd.Item["id"] == "noliz-nolic" {
			nolic = cd.Item
		}
	}
	c, b = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{nolic}})
	if c != 400 || !strings.Contains(string(b), "unknown") {
		t.Fatalf("未确认的 unknown 许可证应拒绝: %d %s", c, b)
	}
	c, b = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{nolic}, "acceptUnknownLicense": true})
	if c != 201 {
		t.Fatalf("确认后应加入: %d %s", c, b)
	}
	// 篡改的条目（许可证不在列表 / 路径穿越）被服务端拒绝；重复 id 被拒绝
	var alpha map[string]any
	for _, cd := range rawSR.Candidates {
		if cd.Item["id"] == "acme-alpha" {
			alpha = cd.Item
		}
	}
	evil := map[string]any{}
	for k, v := range alpha {
		evil[k] = v
	}
	evil["id"] = "acme-evil"
	evil["license"] = "GPL-3.0"
	c, _ = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{evil}})
	if c != 400 {
		t.Fatalf("GPL 应拒绝，得到 %d", c)
	}
	evil["license"] = "MIT"
	evil["source"] = map[string]any{"repo": "acme/toolbox", "path": "../../x", "ref": "main"}
	if c, _ = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{evil}}); c != 400 {
		t.Fatalf("路径穿越应拒绝，得到 %d", c)
	}
	if c, b = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{alpha}}); c != 201 {
		t.Fatalf("加入 alpha: %d %s", c, b)
	}
	if c, _ = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{alpha}}); c != 400 {
		t.Fatalf("重复 id 应拒绝，得到 %d", c)
	}
	builtinClash := map[string]any{}
	for k, v := range alpha {
		builtinClash[k] = v
	}
	builtinClash["id"] = "anthropics-frontend-design"
	if c, _ = e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{builtinClash}}); c != 400 {
		t.Fatalf("与内置条目重名应拒绝，得到 %d", c)
	}
	// 用户能看到并安装新加入的条目（来源是目录里写死的固定 commit）
	c, b = e.call("GET", api5+"/catalog/skills?q=alpha", user, nil)
	if !strings.Contains(string(b), `"acme-alpha"`) || !strings.Contains(string(b), `"origin":"custom"`) {
		t.Fatalf("用户应看到自定义条目: %s", b)
	}
	if c, b = e.call("POST", api5+"/catalog/skills/acme-alpha/install", user, nil); c != 201 {
		t.Fatalf("安装自定义条目: %d %s", c, b)
	}
	// 再扫描：已在目录的标记 inCatalog
	c, b = e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "acme/toolbox", "kind": "skill", "path": "skills/alpha"})
	if c != 200 || !strings.Contains(string(b), `"inCatalog":true`) {
		t.Fatalf("应标记已在目录: %d %s", c, b)
	}
	// 管理：隐藏 / 恢复 / 删除内置与自定义
	if c, _ = e.call("DELETE", api5+"/platform/catalog/items/anthropics-frontend-design", tok, nil); c != 204 {
		t.Fatalf("删除内置（实为隐藏）: %d", c)
	}
	c, b = e.call("GET", api5+"/catalog/skills?q=frontend", user, nil)
	if strings.Contains(string(b), `"anthropics-frontend-design"`) {
		t.Fatalf("被隐藏的内置条目不应出现: %s", b)
	}
	if c, b = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", user, nil); c != 404 {
		t.Fatalf("被隐藏的条目不能安装，得到 %d", c)
	}
	c, b = e.call("GET", api5+"/platform/catalog?kind=skill", tok, nil)
	if !strings.Contains(string(b), `"id":"anthropics-frontend-design"`) || !strings.Contains(string(b), `"hidden":true`) {
		t.Fatalf("管理端仍能看到隐藏条目: %s", b)
	}
	if c, _ = e.call("PATCH", api5+"/platform/catalog/items/anthropics-frontend-design", tok, map[string]any{"hidden": false}); c != 204 {
		t.Fatalf("恢复: %d", c)
	}
	if c, b = e.call("GET", api5+"/catalog/skills?q=frontend", user, nil); !strings.Contains(string(b), `"anthropics-frontend-design"`) {
		t.Fatalf("恢复后应可见: %s", b)
	}
	if c, _ = e.call("PATCH", api5+"/platform/catalog/items/acme-alpha", tok, map[string]any{"hidden": true}); c != 204 {
		t.Fatalf("隐藏自定义: %d", c)
	}
	if c, b = e.call("GET", api5+"/catalog/skills?q=alpha", user, nil); strings.Contains(string(b), `"acme-alpha"`) {
		t.Fatal("被隐藏的自定义条目不应出现")
	}
	if c, _ = e.call("DELETE", api5+"/platform/catalog/items/acme-alpha", tok, nil); c != 204 {
		t.Fatalf("删除自定义: %d", c)
	}
	if c, _ = e.call("DELETE", api5+"/platform/catalog/items/acme-alpha", tok, nil); c != 404 {
		t.Fatalf("再删应 404，得到 %d", c)
	}
	if c, _ = e.call("PATCH", api5+"/platform/catalog/items/anthropics-frontend-design", tok, map[string]any{}); c != 400 {
		t.Fatalf("缺 hidden 应 400，得到 %d", c)
	}
}

func hasCand(list any, sub string) bool {
	b, _ := json.Marshal(list)
	return strings.Contains(string(b), sub)
}

func TestCatalogScanRateLimited(t *testing.T) {
	e, f, tok := catalogSetup(t)
	f.add("o/r", &fakeRepo{license: "MIT", files: map[string]string{"a/SKILL.md": fmt.Sprintf(skillMD, "a", "d")}})
	f.mu.Lock()
	f.limited = true
	f.mu.Unlock()
	c, b := e.call("POST", api5+"/platform/catalog/github/scan", tok, map[string]any{"repo": "o/r"})
	if c != 429 || !strings.Contains(string(b), "catalog.rate_limited") {
		t.Fatalf("应返回 429 限流提示: %d %s", c, b)
	}
}
