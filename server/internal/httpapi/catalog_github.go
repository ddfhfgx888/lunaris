package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// GitHub 在线获取：只读、只访问 api.github.com / raw.githubusercontent.com / codeload.github.com。
// 安全要点：主机白名单（含重定向每一跳）；复用 web_fetch 的“解析后逐个 IP 检查再直连”拨号器，永不连内网；
// 单文件 ≤1MB、整包 ≤5MB、文件数 ≤200；路径穿越与符号链接一律拒绝 / 跳过；只读文本文件；
// 响应缓存（内存 + 数据库，TTL 1 小时，ETag 条件请求）；遇到限流记录截止时间并快速失败；
// 令牌只从环境变量 GITHUB_TOKEN 读取，只发给白名单主机，不写进代码也不写进日志。

const (
	ghTTL         = time.Hour
	ghMaxFile     = 1 << 20
	ghMaxPack     = 5 << 20
	ghMaxFiles    = 200
	ghMaxTreeBody = 8 << 20
	ghDBMaxBody   = 4 << 20
	ghMemMax      = 400
)

var ghAllowedHosts = map[string]bool{"api.github.com": true, "raw.githubusercontent.com": true, "codeload.github.com": true}

type githubEnv struct {
	apiBase, rawBase string
	client           *http.Client
	hostOK           func(host string) bool // 请求目标与每一次重定向都要通过
	token            func() string
	ttl              time.Duration
	now              func() time.Time
}

func ghRedirectCheck(e *githubEnv) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("重定向次数过多")
		}
		if !e.hostOK(req.URL.Host) {
			return fmt.Errorf("不允许重定向到 %s", req.URL.Hostname())
		}
		return nil
	}
}

// defaultGithubEnv 是线上环境：固定的 https 地址、只允许 443 端口与白名单主机，不走环境代理。
func defaultGithubEnv() *githubEnv {
	fe := defaultFetchEnv()
	fe.portOK = func(p string) bool { return p == "443" }
	e := &githubEnv{
		apiBase: "https://api.github.com", rawBase: "https://raw.githubusercontent.com",
		hostOK: func(h string) bool { return ghAllowedHosts[strings.ToLower(h)] },
		token:  func() string { return strings.TrimSpace(os.Getenv("GITHUB_TOKEN")) },
		ttl:    ghTTL, now: time.Now,
	}
	c := fe.client()
	c.Timeout = 30 * time.Second
	c.CheckRedirect = ghRedirectCheck(e)
	e.client = c
	return e
}

// githubCatalogEnv 与 webFetchEnv 一样：线上固定，测试在包内替换。
var githubCatalogEnv = defaultGithubEnv()

var (
	errGHNotFound = errors.New("GitHub 上找不到该仓库、版本或路径")
	errGHTooBig   = errors.New("文件超过大小上限")
)

type ghRateLimitErr struct{ until time.Time }

func (e *ghRateLimitErr) Error() string {
	d := time.Until(e.until).Round(time.Minute)
	if d < time.Minute {
		d = time.Minute
	}
	return fmt.Sprintf("GitHub 请求被限流，约 %d 分钟后再试（管理员可在服务器设置 GITHUB_TOKEN 提高额度）", int(d/time.Minute))
}

type ghEntry struct {
	body    []byte
	etag    string
	fetched time.Time
}

// ghCache 是内存缓存；数据库表 github_cache 是第二层。
type ghCache struct {
	mu           sync.Mutex
	m            map[string]*ghEntry
	blockedUntil time.Time
	hits, misses int // 仅测试观察
	reqs         int // 实际发出的 HTTP 请求数（含条件请求）
}

func (c *ghCache) get(k string) *ghEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[k]
}

func (c *ghCache) put(k string, e *ghEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*ghEntry{}
	}
	if len(c.m) >= ghMemMax {
		for kk := range c.m { // 简单淘汰：随机删一半
			delete(c.m, kk)
			if len(c.m) <= ghMemMax/2 {
				break
			}
		}
	}
	c.m[k] = e
}

// ghGet 读取 GitHub 上的一个资源。kind 是 "api" 或 "raw"，p 是以 / 开头的路径（含查询串）。
// limit 是允许的最大响应字节数，超过返回 errGHTooBig。
func (s *Server) ghGet(ctx context.Context, kind, p, accept string, limit int64) ([]byte, error) {
	env := githubCatalogEnv
	key := kind + ":" + p
	now := env.now()
	if e := s.gh.get(key); e != nil && now.Sub(e.fetched) < env.ttl {
		s.gh.mu.Lock()
		s.gh.hits++
		s.gh.mu.Unlock()
		return e.body, nil
	}
	// 数据库缓存
	var stale *ghEntry
	if s.DB != nil {
		var body []byte
		var etag string
		var at time.Time
		if s.DB.QueryRow(ctx, `SELECT body, etag, fetched_at FROM github_cache WHERE key=$1`, key).Scan(&body, &etag, &at) == nil {
			e := &ghEntry{body: body, etag: etag, fetched: at}
			if now.Sub(at) < env.ttl {
				s.gh.put(key, e)
				s.gh.mu.Lock()
				s.gh.hits++
				s.gh.mu.Unlock()
				return body, nil
			}
			stale = e
		}
	}
	if m := s.gh.get(key); m != nil && stale == nil {
		stale = m
	}
	s.gh.mu.Lock()
	s.gh.misses++
	if now.Before(s.gh.blockedUntil) {
		until := s.gh.blockedUntil
		s.gh.mu.Unlock()
		if stale != nil { // 限流期间宁可用旧数据
			return stale.body, nil
		}
		return nil, &ghRateLimitErr{until}
	}
	s.gh.reqs++
	s.gh.mu.Unlock()

	base := env.apiBase
	if kind == "raw" {
		base = env.rawBase
	}
	u, err := url.Parse(base + p)
	if err != nil || !env.hostOK(u.Host) {
		return nil, errors.New("不允许访问该地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Lunaris-Catalog")
	if accept != "" {
		req.Header.Set("Accept", accept)
	} else if kind == "api" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	if kind == "api" {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	if t := env.token(); t != "" && env.hostOK(u.Host) {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	if stale != nil && stale.etag != "" {
		req.Header.Set("If-None-Match", stale.etag)
	}
	resp, err := env.client.Do(req)
	if err != nil {
		return nil, friendlyFetchErr(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && stale != nil:
		stale.fetched = env.now()
		s.gh.put(key, stale)
		if s.DB != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE github_cache SET fetched_at=now() WHERE key=$1`, key)
		}
		return stale.body, nil
	case resp.StatusCode == http.StatusNotFound:
		return nil, errGHNotFound
	case resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "")):
		until := env.now().Add(15 * time.Minute)
		if v := resp.Header.Get("X-RateLimit-Reset"); v != "" {
			var sec int64
			if _, e := fmt.Sscan(v, &sec); e == nil && sec > 0 {
				until = time.Unix(sec, 0)
			}
		} else if v := resp.Header.Get("Retry-After"); v != "" {
			var sec int
			if _, e := fmt.Sscan(v, &sec); e == nil && sec > 0 {
				until = env.now().Add(time.Duration(sec) * time.Second)
			}
		}
		if until.Before(env.now().Add(time.Minute)) {
			until = env.now().Add(time.Minute)
		}
		if until.After(env.now().Add(time.Hour)) {
			until = env.now().Add(time.Hour)
		}
		s.gh.mu.Lock()
		s.gh.blockedUntil = until
		s.gh.mu.Unlock()
		return nil, &ghRateLimitErr{until}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errGHTooBig
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, friendlyFetchErr(err)
	}
	if int64(len(body)) > limit {
		return nil, errGHTooBig
	}
	e := &ghEntry{body: body, etag: resp.Header.Get("ETag"), fetched: env.now()}
	s.gh.put(key, e)
	if s.DB != nil && len(body) <= ghDBMaxBody {
		_, _ = s.DB.Exec(ctx, `INSERT INTO github_cache (key,etag,body,fetched_at) VALUES ($1,$2,$3,now())
			ON CONFLICT (key) DO UPDATE SET etag=$2, body=$3, fetched_at=now()`, key, e.etag, body)
		if rand.IntN(50) == 0 { // 顺手清掉很久没用的缓存
			_, _ = s.DB.Exec(ctx, `DELETE FROM github_cache WHERE fetched_at < now() - interval '30 days'`)
		}
	}
	return body, nil
}

// ---------- 解析仓库地址 ----------

type ghTarget struct{ Owner, Repo, Ref, Path string }

func (t ghTarget) full() string { return t.Owner + "/" + t.Repo }

var ghURLRe = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+?)(?:\.git)?(?:/(?:tree|blob)/(.+))?/?$`)

// parseGHTarget 接受 owner/repo、https://github.com/owner/repo[/tree/ref/path]，再叠加显式的 ref / path。
func parseGHTarget(repo, ref, p string) (*ghTarget, error) {
	repo = strings.TrimSpace(repo)
	t := &ghTarget{}
	switch {
	case strings.HasPrefix(repo, "https://"):
		m := ghURLRe.FindStringSubmatch(strings.TrimRight(repo, "/"))
		if m == nil {
			return nil, errors.New("只支持 github.com 的仓库地址")
		}
		t.Owner, t.Repo = m[1], m[2]
		if m[3] != "" && ref == "" && p == "" {
			// /tree/<ref>/<path>：ref 里可能含 /，无法区分；取第一段作为 ref，其余作为路径（含 / 的分支请显式传 ref）
			seg := strings.SplitN(m[3], "/", 2)
			t.Ref = seg[0]
			if len(seg) > 1 {
				t.Path = seg[1]
			}
		}
	case strings.Contains(repo, "://") || strings.Contains(repo, "@"):
		return nil, errors.New("只支持 GitHub 仓库（owner/repo 或 https://github.com/owner/repo）")
	default:
		parts := strings.Split(strings.Trim(repo, "/"), "/")
		if len(parts) != 2 {
			return nil, errors.New("仓库应写成 owner/repo")
		}
		t.Owner, t.Repo = parts[0], strings.TrimSuffix(parts[1], ".git")
	}
	if ref != "" {
		t.Ref = ref
	}
	if p != "" {
		if strings.HasPrefix(p, "/") {
			return nil, errors.New("路径不合法")
		}
		t.Path = strings.TrimSuffix(p, "/")
	}
	if !catalogRepoRe.MatchString(t.full()) {
		return nil, errors.New("仓库名称不合法")
	}
	if t.Ref != "" && !safeRef(t.Ref) {
		return nil, errors.New("ref 不合法")
	}
	if !safeRepoPath(t.Path) {
		return nil, errors.New("路径不合法")
	}
	return t, nil
}

func escPath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// resolveCommit 把 ref（分支 / 标签 / commit）解析成 40 位 commit；为空时用仓库默认分支。
func (s *Server) resolveCommit(ctx context.Context, t *ghTarget) (string, error) {
	if commitRe.MatchString(t.Ref) {
		return t.Ref, nil
	}
	ref := t.Ref
	if ref == "" {
		ref = "HEAD"
	}
	b, err := s.ghGet(ctx, "api", "/repos/"+t.Owner+"/"+t.Repo+"/commits/"+escPath(ref), "application/vnd.github.sha", 1024)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(b))
	if !commitRe.MatchString(sha) {
		return "", errors.New("GitHub 返回的提交号格式不对")
	}
	return sha, nil
}

type ghTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

func (s *Server) ghTree(ctx context.Context, t *ghTarget, commit string) ([]ghTreeEntry, error) {
	b, err := s.ghGet(ctx, "api", "/repos/"+t.Owner+"/"+t.Repo+"/git/trees/"+commit+"?recursive=1", "", ghMaxTreeBody)
	if err != nil {
		return nil, err
	}
	var tr struct {
		Truncated bool          `json:"truncated"`
		Tree      []ghTreeEntry `json:"tree"`
	}
	if json.Unmarshal(b, &tr) != nil {
		return nil, errors.New("无法解析 GitHub 返回的目录树")
	}
	if tr.Truncated {
		return nil, errors.New("仓库文件太多，GitHub 返回的目录树被截断；请指定更小的路径或改用其它仓库")
	}
	return tr.Tree, nil
}

func (s *Server) ghRaw(ctx context.Context, t *ghTarget, commit, p string) ([]byte, error) {
	return s.ghGet(ctx, "raw", "/"+t.Owner+"/"+t.Repo+"/"+commit+"/"+escPath(p), "", ghMaxFile)
}

// ---------- 许可证识别 ----------

// detectSPDX 根据 LICENSE 文本判断常见的宽松许可证；识别不出返回 unknown。
func detectSPDX(text string) string {
	t := strings.ToLower(text)
	if len(t) > 20000 {
		t = t[:20000]
	}
	norm := strings.Join(strings.Fields(t), " ")
	has := func(ss ...string) bool {
		for _, x := range ss {
			if !strings.Contains(norm, x) {
				return false
			}
		}
		return true
	}
	switch {
	case has("all rights reserved") && has("proprietary") || has("use of these materials") && has("all rights reserved"):
		return licenseUnknown
	case has("apache license") && has("version 2.0"):
		return "Apache-2.0"
	case has("permission is hereby granted, free of charge") && has("the above copyright notice and this permission notice") && !has("gnu general public"):
		return "MIT"
	case has("mozilla public license") && has("2.0"):
		return "MPL-2.0"
	case has("redistribution and use in source and binary forms") && has("neither the name"):
		return "BSD-3-Clause"
	case has("redistribution and use in source and binary forms") && has("this list of conditions"):
		return "BSD-2-Clause"
	case has("permission to use, copy, modify, and/or distribute this software for any purpose with or without fee"):
		return "ISC"
	case has("cc0 1.0 universal") || has("creative commons zero"):
		return "CC0-1.0"
	case has("this is free and unencumbered software released into the public domain"):
		return "Unlicense"
	case has("attribution 4.0 international"):
		return "CC-BY-4.0"
	}
	return licenseUnknown
}

func isAllowedLicense(l string) bool {
	return l != licenseUnknown && l != "" && isIn(catalogLicenses, l)
}

func isIn(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// repoLicense 读取仓库级许可证（GitHub 的识别结果）；没有 / 识别不出返回 unknown。
func (s *Server) repoLicense(ctx context.Context, t *ghTarget) string {
	b, err := s.ghGet(ctx, "api", "/repos/"+t.Owner+"/"+t.Repo+"/license", "", 1<<20)
	if err != nil {
		return licenseUnknown
	}
	var lr struct {
		License struct {
			SPDX string `json:"spdx_id"`
		} `json:"license"`
	}
	if json.Unmarshal(b, &lr) != nil || lr.License.SPDX == "" || lr.License.SPDX == "NOASSERTION" {
		return licenseUnknown
	}
	return lr.License.SPDX
}

var licenseFileRe = regexp.MustCompile(`(?i)^(licen[sc]e|copying)(\.(md|txt|markdown))?$`)

// ---------- 拉取技能包 ----------

type ghSkillPack struct {
	Zip      []byte
	Commit   string
	Files    int
	Skipped  []string // 被跳过的文件及原因
	License  string   // 技能目录自带 LICENSE 的识别结果；没有则为空
	TotalLen int
}

var ghTextExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".sh": true, ".bash": true, ".html": true, ".htm": true, ".css": true, ".scss": true,
	".xml": true, ".csv": true, ".tsv": true, ".sql": true, ".rb": true, ".go": true, ".rs": true, ".java": true, ".c": true, ".h": true, ".cpp": true,
	".hpp": true, ".cs": true, ".php": true, ".swift": true, ".kt": true, ".r": true, ".ini": true, ".cfg": true, ".conf": true, ".tex": true,
	".rst": true, ".svg": true, ".ps1": true, ".bat": true, ".lua": true, ".gitignore": true, ".example": true, ".mdx": true, ".jinja": true, ".j2": true,
}

func looksText(b []byte) bool { return utf8.Valid(b) && !bytes.Contains(b, []byte{0}) }

func textCandidate(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	if ext == "" {
		return true // LICENSE、Makefile、Dockerfile 等，下载后再检查内容
	}
	return ghTextExts[ext]
}

// fetchSkillPack 把 GitHub 上的技能（目录或单个 SKILL.md）拉成一个 zip，之后走与上传完全相同的校验。
func (s *Server) fetchSkillPack(ctx context.Context, src catalogSource, single bool) (*ghSkillPack, error) {
	t, err := parseGHTarget(src.Repo, src.Ref, src.Path)
	if err != nil {
		return nil, err
	}
	if t.Ref == "" {
		return nil, errors.New("技能来源缺少 ref")
	}
	commit, err := s.resolveCommit(ctx, t)
	if err != nil {
		return nil, err
	}
	pack := &ghSkillPack{Commit: commit}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if single {
		b, err := s.ghRaw(ctx, t, commit, t.Path)
		if err != nil {
			return nil, ghFriendly(err)
		}
		if !looksText(b) {
			return nil, errors.New("SKILL.md 不是文本文件")
		}
		if err := add("SKILL.md", b); err != nil {
			return nil, err
		}
		pack.Files, pack.TotalLen = 1, len(b)
	} else {
		tree, err := s.ghTree(ctx, t, commit)
		if err != nil {
			return nil, ghFriendly(err)
		}
		prefix := ""
		if t.Path != "" {
			prefix = t.Path + "/"
		}
		var picks []ghTreeEntry
		for _, e := range tree {
			if !strings.HasPrefix(e.Path, prefix) || e.Path == t.Path {
				continue
			}
			rel := strings.TrimPrefix(e.Path, prefix)
			if !safeRepoPath(e.Path) || !safeRepoPath(rel) {
				return nil, fmt.Errorf("包含不安全的路径：%s", e.Path)
			}
			switch {
			case e.Type == "tree":
				continue
			case e.Mode == "120000":
				pack.Skipped = append(pack.Skipped, rel+"（符号链接，不跟随）")
			case e.Type != "blob":
				pack.Skipped = append(pack.Skipped, rel+"（子模块，不读取）")
			case !textCandidate(rel):
				pack.Skipped = append(pack.Skipped, rel+"（二进制或非文本文件）")
			case e.Size > ghMaxFile:
				pack.Skipped = append(pack.Skipped, rel+"（超过 1MB）")
			default:
				picks = append(picks, e)
			}
		}
		if len(picks) == 0 {
			return nil, errors.New("该路径下没有可读取的文本文件")
		}
		if len(picks) > ghMaxFiles {
			return nil, fmt.Errorf("文件数超过 %d", ghMaxFiles)
		}
		var sum int64
		for _, e := range picks {
			sum += e.Size
		}
		if sum > ghMaxPack {
			return nil, fmt.Errorf("技能包超过 %dMB", ghMaxPack>>20)
		}
		sort.Slice(picks, func(i, j int) bool { return picks[i].Path < picks[j].Path })
		type res struct {
			data []byte
			err  error
		}
		results := make([]res, len(picks)) // 与排序后的 picks 一一对应
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, e := range picks {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				b, err := s.ghRaw(ctx, t, commit, e.Path)
				results[i] = res{b, err}
			}()
		}
		wg.Wait()
		var total int
		for i, e := range picks {
			rel := strings.TrimPrefix(e.Path, prefix)
			r := results[i]
			if r.err != nil {
				return nil, ghFriendly(r.err)
			}
			if !looksText(r.data) { // 扩展名像文本、内容却不是：跳过
				pack.Skipped = append(pack.Skipped, rel+"（内容不是文本）")
				continue
			}
			total += len(r.data)
			if total > ghMaxPack {
				return nil, fmt.Errorf("技能包超过 %dMB", ghMaxPack>>20)
			}
			if licenseFileRe.MatchString(rel) {
				pack.License = detectSPDX(string(r.data))
			}
			if err := add(rel, r.data); err != nil {
				return nil, err
			}
			pack.Files++
		}
		pack.TotalLen = total
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	pack.Zip = buf.Bytes()
	return pack, nil
}

func ghFriendly(err error) error {
	switch {
	case errors.Is(err, errGHTooBig):
		return errors.New("有文件超过 1MB 上限")
	}
	return err
}
