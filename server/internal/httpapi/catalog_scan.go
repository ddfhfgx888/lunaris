package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 管理员扫描 GitHub 仓库：找出符合 Skill 规范的目录（含 SKILL.md）与 MCP 描述（server.json / README 里的 mcpServers 配置），
// 返回候选条目供一键加入目录。扫描只做读取；真正安装时才拉取整个技能包并走完整校验。

const maxScanSkills = 60

type scanCandidate struct {
	Item         catalogItem `json:"item"`
	InCatalog    bool        `json:"inCatalog"`
	Valid        bool        `json:"valid"`
	Error        string      `json:"error,omitempty"`
	Warnings     []string    `json:"warnings"`
	LicenseOK    bool        `json:"licenseOk"`
	LicenseFrom  string      `json:"licenseSource,omitempty"`
	Installable  bool        `json:"installable"`
	Unsupported  string      `json:"unsupportedReason,omitempty"`
	Files        int         `json:"files,omitempty"`
	Bytes        int64       `json:"bytes,omitempty"`
	SkippedCount int         `json:"skippedCount,omitempty"`
}

var slugBad = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.Trim(slugBad.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 80 {
		s = strings.Trim(s[:80], "-")
	}
	return s
}

func (s *Server) adminScanGitHub(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repo string `json:"repo"`
		Ref  string `json:"ref"`
		Path string `json:"path"`
		Kind string `json:"kind"` // 可选：skill | mcp，缺省两种都找
	}
	if !decode(w, r, &in) {
		return
	}
	t, err := parseGHTarget(in.Repo, in.Ref, in.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "catalog.invalid_repo", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	res, err := s.scanGitHub(ctx, t, in.Kind)
	if err != nil {
		if errors.Is(err, errGHNotFound) {
			writeErr(w, http.StatusNotFound, "catalog.repo_not_found", err.Error())
			return
		}
		writeGHErr(w, err)
		return
	}
	s.audit(r, "catalog.scan", "github", t.full(), map[string]any{"ref": t.Ref, "path": t.Path, "candidates": len(res.Candidates)})
	writeJSON(w, http.StatusOK, res)
}

type scanResult struct {
	Repo          string          `json:"repo"`
	Ref           string          `json:"ref"`
	Commit        string          `json:"commit"`
	Path          string          `json:"path,omitempty"`
	License       string          `json:"license"`
	LicenseUnsure bool            `json:"licenseUnknown"`
	Candidates    []scanCandidate `json:"candidates"`
	Truncated     bool            `json:"truncated"`
}

func (s *Server) scanGitHub(ctx context.Context, t *ghTarget, kind string) (*scanResult, error) {
	commit, err := s.resolveCommit(ctx, t)
	if err != nil {
		return nil, err
	}
	tree, err := s.ghTree(ctx, t, commit)
	if err != nil {
		return nil, err
	}
	repoLic := s.repoLicense(ctx, t)
	res := &scanResult{Repo: t.full(), Ref: t.Ref, Commit: commit, Path: t.Path, License: repoLic, LicenseUnsure: repoLic == licenseUnknown, Candidates: []scanCandidate{}}
	if res.Ref == "" {
		res.Ref = "HEAD"
	}
	existing, _ := s.loadCatalog(ctx, "", true)
	inCat := map[string]bool{}
	for _, e := range existing {
		if e.Source.Repo != "" {
			inCat[strings.ToLower(e.Source.Repo+"|"+e.Source.Path)] = true
		}
	}
	prefix := ""
	if t.Path != "" {
		prefix = t.Path + "/"
	}
	under := func(p string) bool { return t.Path == "" || p == t.Path || strings.HasPrefix(p, prefix) }
	blobs := map[string]ghTreeEntry{}
	for _, e := range tree {
		if e.Type == "blob" && safeRepoPath(e.Path) {
			blobs[e.Path] = e
		}
	}
	author := t.Owner

	// ---- 技能 ----
	if kind == "" || kind == "skill" {
		var dirs []string
		for p, e := range blobs {
			if path.Base(p) == "SKILL.md" && under(p) && e.Mode != "120000" {
				dirs = append(dirs, path.Dir(p))
			}
		}
		sort.Strings(dirs)
		if len(dirs) > maxScanSkills {
			dirs, res.Truncated = dirs[:maxScanSkills], true
		}
		for _, dir := range dirs {
			d := dir
			if d == "." {
				d = ""
			}
			c := s.skillCandidate(ctx, t, commit, d, blobs, repoLic, author, inCat)
			res.Candidates = append(res.Candidates, c)
		}
	}

	// ---- MCP ----
	if kind == "" || kind == "mcp" {
		res.Candidates = append(res.Candidates, s.mcpCandidates(ctx, t, commit, blobs, repoLic, author, inCat, under)...)
	}
	return res, nil
}

func (s *Server) skillCandidate(ctx context.Context, t *ghTarget, commit, dir string, blobs map[string]ghTreeEntry, repoLic, author string, inCat map[string]bool) scanCandidate {
	skillPath := path.Join(dir, "SKILL.md")
	c := scanCandidate{Warnings: []string{}}
	it := catalogItem{Kind: "skill", Author: author, Category: "other", Install: catalogInstall{Type: "skill-dir"},
		Source: catalogSource{Repo: t.full(), Path: dir, Ref: commit}}
	if dir == "" {
		it.Source.Path = ""
	}
	b, err := s.ghRaw(ctx, t, commit, skillPath)
	if err != nil {
		c.Item, c.Error = it, "无法读取 SKILL.md："+err.Error()
		c.Item.ID = slugify(t.Owner + "-" + path.Base(dir))
		return c
	}
	meta, _, perr := parseSkillMD(b)
	if perr != nil {
		c.Item, c.Error = it, perr.Error()
		c.Item.ID = slugify(t.Owner + "-" + path.Base(dir))
		return c
	}
	it.Name = meta.Name
	it.Description = shortText(strings.Join(strings.Fields(meta.Description), " "), 500)
	it.ID = slugify(t.Owner + "-" + meta.Name)
	it.Homepage = "https://github.com/" + t.full() + "/tree/" + commit
	if dir != "" {
		it.Homepage += "/" + dir
	}
	// 统计目录内文件数量与大小（来自目录树，不额外请求）
	pfx := dir
	if pfx != "" {
		pfx += "/"
	}
	var files, skipped int
	var bytes int64
	for p, e := range blobs {
		if !strings.HasPrefix(p, pfx) {
			continue
		}
		rel := strings.TrimPrefix(p, pfx)
		if e.Mode == "120000" || !textCandidate(rel) || e.Size > ghMaxFile {
			skipped++
			continue
		}
		files++
		bytes += e.Size
	}
	c.Files, c.Bytes, c.SkippedCount = files, bytes, skipped
	if files > ghMaxFiles {
		c.Warnings = append(c.Warnings, fmt.Sprintf("文件数 %d 超过上限 %d，安装会失败", files, ghMaxFiles))
	}
	if bytes > ghMaxPack {
		c.Warnings = append(c.Warnings, "文本文件总大小超过 5MB，安装会失败")
	}
	if skipped > 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%d 个二进制 / 超大文件 / 符号链接不会被安装，技能可能缺少依赖文件", skipped))
	}
	// 许可证：技能目录自带 LICENSE > frontmatter 声明的 SPDX > 仓库级
	lic, from := "", ""
	for p := range blobs {
		if strings.HasPrefix(p, pfx) && !strings.Contains(strings.TrimPrefix(p, pfx), "/") && licenseFileRe.MatchString(strings.TrimPrefix(p, pfx)) {
			if lb, err := s.ghRaw(ctx, t, commit, p); err == nil {
				lic, from = detectSPDX(string(lb)), "skill-license-file"
			}
			break
		}
	}
	if lic == "" && isAllowedLicense(meta.License) {
		lic, from = meta.License, "frontmatter"
	}
	if lic == "" {
		lic, from = repoLic, "repo"
	}
	it.License = lic
	c.LicenseFrom = from
	c.LicenseOK = isAllowedLicense(lic)
	if !c.LicenseOK {
		c.Warnings = append(c.Warnings, "许可证未识别或不在允许列表内，请核对该技能是否允许再分发 / 使用后再加入")
	}
	finishCandidate(&c, it, inCat)
	return c
}

func finishCandidate(c *scanCandidate, it catalogItem, inCat map[string]bool) {
	c.Item = it
	c.InCatalog = inCat[strings.ToLower(it.Source.Repo+"|"+it.Source.Path)]
	if err := validateCatalogItem(&it, true); err != nil {
		c.Error = err.Error()
	}
	c.Valid = c.Error == ""
	e := catalogEntry{catalogItem: it}
	c.Installable, c.Unsupported = e.installable()
}

// ---------- MCP 描述 ----------

type registryServer struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Repository  struct {
		URL string `json:"url"`
	} `json:"repository"`
	WebsiteURL string `json:"websiteUrl"`
	Remotes    []struct {
		Type    string `json:"type"`
		URL     string `json:"url"`
		Headers []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			IsRequired  bool   `json:"isRequired"`
			IsSecret    bool   `json:"isSecret"`
			Value       string `json:"value"`
		} `json:"headers"`
		Variables map[string]struct {
			Description string `json:"description"`
			IsRequired  bool   `json:"isRequired"`
		} `json:"variables"`
	} `json:"remotes"`
	Packages []struct {
		RegistryType string `json:"registryType"`
		Identifier   string `json:"identifier"`
		Version      string `json:"version"`
		Env          []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			IsRequired  bool   `json:"isRequired"`
			IsSecret    bool   `json:"isSecret"`
		} `json:"environmentVariables"`
	} `json:"packages"`
}

var anyPlaceholder = regexp.MustCompile(`\{[^{}]*\}`)

// shortText 把文本压成单行并按字数截断（含省略号不超过 n 字），保证落在目录条目的长度限制内。
func shortText(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}
