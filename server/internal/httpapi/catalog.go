package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 技能 / MCP 市场（目录）。
// 内置清单在 catalog/*.json（go:embed），只含元数据与来源引用，不含任何技能文件内容；
// 技能在安装时才从 GitHub 按固定的 commit 实时拉取，并走与手动上传完全相同的校验与安全扫描。
// 管理员的增删保存在 catalog_items 表：自定义条目（builtin=false）与对内置条目的隐藏（builtin=true,hidden=true）。

//go:embed catalog/skills.json
var catalogSkillsJSON []byte

//go:embed catalog/mcp.json
var catalogMCPJSON []byte

//go:embed catalog/personas.json
var catalogPersonasJSON []byte

//go:embed catalog/assistants.json
var catalogAssistantsJSON []byte

type catalogSource struct {
	Repo string `json:"repo,omitempty"` // owner/repo
	Path string `json:"path,omitempty"`
	Ref  string `json:"ref,omitempty"` // commit / tag / 分支；内置条目都是 40 位 commit
	URL  string `json:"url,omitempty"` // 展示用的来源链接
}

type catalogField struct {
	Key         string `json:"key"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
}

type catalogHeader struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	Template    string `json:"template,omitempty"` // 含 {value}，如 "Bearer {value}"
	Required    bool   `json:"required,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
}

type catalogInstall struct {
	Type      string          `json:"type"`                // skill-dir | skill-md | remote | command
	Transport string          `json:"transport,omitempty"` // remote：http | sse
	URL       string          `json:"url,omitempty"`       // remote：可含 {占位}，只允许出现在路径或查询里
	Auth      string          `json:"auth,omitempty"`      // none | token | optional-token | oauth
	Params    []catalogField  `json:"params,omitempty"`
	Headers   []catalogHeader `json:"headers,omitempty"`
	Command   string          `json:"command,omitempty"` // command：npx / uvx ...
	Args      []string        `json:"args,omitempty"`
	Env       []catalogField  `json:"env,omitempty"`
	Requires  []string        `json:"requires,omitempty"` // node | uv | python | docker
}

type catalogItem struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"` // skill | mcp
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Category    string         `json:"category"`
	Tags        []string       `json:"tags,omitempty"`
	Author      string         `json:"author,omitempty"`
	Homepage    string         `json:"homepage,omitempty"`
	License     string         `json:"license"` // SPDX；unknown 表示识别不出（仅管理员确认后可加入）
	LicenseNote string         `json:"licenseNote,omitempty"`
	Source      catalogSource  `json:"source"`
	Install     catalogInstall `json:"install"`
	// 个性化预设（kind=persona）的内容；其它类型为空
	Persona *personaSpec `json:"persona,omitempty"`
	// 示例口吻（kind=persona，1~2 句）
	Sample []string `json:"sample,omitempty"`
	// 任务助手（kind=assistant）的内容
	Assistant *assistantSpec `json:"assistant,omitempty"`
}

var catalogCategories = []struct{ ID, Name string }{
	{"docs", "文档处理"}, {"dev", "开发"}, {"data", "数据分析"}, {"design", "设计"}, {"writing", "写作"},
	{"research", "研究"}, {"productivity", "效率工具"}, {"browser", "浏览器与自动化"}, {"search", "搜索"}, {"other", "其他"},
}

// 允许收录的许可证（SPDX）。LicenseRef-hosted-service 仅用于“只保存连接地址的托管 MCP 服务”。
var catalogLicenses = []string{"MIT", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "CC0-1.0", "Unlicense", "MPL-2.0", "0BSD", "CC-BY-4.0", "LicenseRef-hosted-service", licenseLunarisOriginal}

const licenseUnknown = "unknown"

// licenseLunarisOriginal 仅用于个性化预设：Lunaris 自己编写的原创内容。
const licenseLunarisOriginal = "LicenseRef-Lunaris-original"

var (
	catalogIDRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,79}$`)
	catalogRepoRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)
	catalogSegRe   = regexp.MustCompile(`^[A-Za-z0-9_.@+= ,()\[\]-]{1,100}$`)
	catalogRefRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	catalogParamRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)
	catalogHdrRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)
	catalogHolder  = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]{0,31})\}`)
	commitRe       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	envKeyRe       = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

// safeRepoPath 校验仓库内相对路径：不含 ..、绝对路径、反斜杠、空段与 .git 段。允许为空（仓库根）。
func safeRepoPath(p string) bool {
	if p == "" {
		return true
	}
	if len(p) > 300 || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") || !catalogSegRe.MatchString(seg) {
			return false
		}
	}
	return true
}

func safeRef(ref string) bool {
	return catalogRefRe.MatchString(ref) && !strings.Contains(ref, "..") && !strings.HasSuffix(ref, "/") && !strings.Contains(ref, "//")
}

func isHTTPS(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && p.Hostname() != "" && p.User == nil
}

func categoryOK(c string) bool {
	for _, x := range catalogCategories {
		if x.ID == c {
			return true
		}
	}
	return false
}

// validateCatalogItem 校验一个目录条目（内置清单的测试与管理员加入条目共用）。allowUnknownLicense 仅管理员确认后为真。
func validateCatalogItem(it *catalogItem, allowUnknownLicense bool) error {
	if !catalogIDRe.MatchString(it.ID) {
		return fmt.Errorf("id 只能含小写字母、数字和连字符（2~80 位）")
	}
	if it.Kind != "skill" && it.Kind != "mcp" && it.Kind != "persona" && it.Kind != "assistant" {
		return fmt.Errorf("kind 只能是 skill、mcp、persona 或 assistant")
	}
	if n := len([]rune(strings.TrimSpace(it.Name))); n < 1 || n > 80 {
		return fmt.Errorf("name 需要 1~80 字")
	}
	if n := len([]rune(strings.TrimSpace(it.Description))); n < 1 || n > 500 {
		return fmt.Errorf("description 需要 1~500 字")
	}
	if it.Kind == "persona" {
		return validatePersonaItem(it)
	}
	if it.Kind == "assistant" {
		return validateAssistantItem(it)
	}
	if it.License == licenseLunarisOriginal {
		return fmt.Errorf("原创许可证只能用于个性化预设")
	}
	if !categoryOK(it.Category) {
		return fmt.Errorf("category 无效")
	}
	if len(it.Tags) > 8 {
		return fmt.Errorf("tags 最多 8 个")
	}
	for _, t := range it.Tags {
		if n := len([]rune(t)); n == 0 || n > 24 {
			return fmt.Errorf("tag 需要 1~24 字")
		}
	}
	if len([]rune(it.Author)) > 80 || len([]rune(it.LicenseNote)) > 200 {
		return fmt.Errorf("author / licenseNote 过长")
	}
	if it.Homepage != "" && !isHTTPS(it.Homepage) {
		return fmt.Errorf("homepage 必须是 https 链接")
	}
	switch {
	case slices.Contains(catalogLicenses, it.License):
		if it.License == "LicenseRef-hosted-service" && it.Kind != "mcp" {
			return fmt.Errorf("只有 MCP 托管服务条目可以使用 LicenseRef-hosted-service")
		}
	case it.License == licenseUnknown && allowUnknownLicense:
	case it.License == licenseUnknown:
		return fmt.Errorf("许可证未识别（unknown），需要管理员确认后才能加入")
	default:
		return fmt.Errorf("许可证 %q 不在允许列表内", it.License)
	}
	src := it.Source
	if src.Repo != "" && !catalogRepoRe.MatchString(src.Repo) {
		return fmt.Errorf("source.repo 应为 owner/repo")
	}
	if !safeRepoPath(src.Path) {
		return fmt.Errorf("source.path 不安全")
	}
	if src.Ref != "" && !safeRef(src.Ref) {
		return fmt.Errorf("source.ref 不合法")
	}
	if src.URL != "" && !isHTTPS(src.URL) {
		return fmt.Errorf("source.url 必须是 https 链接")
	}
	if src.Repo == "" && src.URL == "" {
		return fmt.Errorf("必须标注来源（source.repo 或 source.url）")
	}
	in := it.Install
	if it.Kind == "skill" {
		if in.Type != "skill-dir" && in.Type != "skill-md" {
			return fmt.Errorf("技能的 install.type 只能是 skill-dir 或 skill-md")
		}
		if src.Repo == "" || src.Ref == "" {
			return fmt.Errorf("技能必须标注 source.repo 和 source.ref")
		}
		if in.Type == "skill-md" && !strings.HasSuffix(strings.ToLower(src.Path), ".md") {
			return fmt.Errorf("skill-md 的 source.path 必须指向 .md 文件")
		}
		if in.Type == "skill-dir" && strings.HasSuffix(strings.ToLower(src.Path), ".md") {
			return fmt.Errorf("skill-dir 的 source.path 应是目录")
		}
		return nil
	}
	// mcp
	switch in.Type {
	case "remote":
		if in.Transport != "http" && in.Transport != "sse" {
			return fmt.Errorf("远程 MCP 的 transport 只能是 http 或 sse")
		}
		if !slices.Contains([]string{"none", "token", "optional-token", "oauth"}, in.Auth) {
			return fmt.Errorf("auth 只能是 none / token / optional-token / oauth")
		}
		u, err := url.Parse(strings.NewReplacer("{", "x", "}", "x").Replace(in.URL))
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("远程 MCP 地址必须是 https")
		}
		if strings.ContainsAny(u.Host, "{}") {
			return fmt.Errorf("占位符不能出现在主机名里")
		}
		if i := strings.Index(in.URL, "://"); i >= 0 {
			rest := in.URL[i+3:]
			if j := strings.IndexAny(rest, "/?#"); j >= 0 {
				rest = rest[:j]
			}
			if strings.ContainsAny(rest, "{}") {
				return fmt.Errorf("占位符不能出现在主机名里")
			}
		}
		used := map[string]bool{}
		for _, m := range catalogHolder.FindAllStringSubmatch(in.URL, -1) {
			used[m[1]] = true
		}
		seen := map[string]bool{}
		for _, p := range in.Params {
			if !catalogParamRe.MatchString(p.Key) || seen[p.Key] {
				return fmt.Errorf("参数 key 无效或重复：%s", p.Key)
			}
			seen[p.Key] = true
			if p.Secret {
				return fmt.Errorf("参数 %s 不能标为密钥；密钥只能通过请求头提供", p.Key)
			}
			if !used[p.Key] {
				return fmt.Errorf("参数 %s 没有出现在 URL 里", p.Key)
			}
		}
		for k := range used {
			if !seen[k] {
				return fmt.Errorf("URL 里的占位符 {%s} 没有对应参数", k)
			}
		}
		hs := map[string]bool{}
		for _, h := range in.Headers {
			if !catalogHdrRe.MatchString(h.Name) || hs[strings.ToLower(h.Name)] {
				return fmt.Errorf("请求头名称无效或重复：%s", h.Name)
			}
			hs[strings.ToLower(h.Name)] = true
			if h.Template != "" && !strings.Contains(h.Template, "{value}") {
				return fmt.Errorf("请求头 %s 的 template 必须包含 {value}", h.Name)
			}
		}
		if (in.Auth == "token") && len(in.Headers) == 0 {
			return fmt.Errorf("auth=token 的条目需要声明请求头")
		}
	case "command":
		if in.Command == "" || strings.ContainsAny(in.Command, " \t\r\n/\\") {
			return fmt.Errorf("command 需要是单个命令名（如 npx、uvx）")
		}
		if len(in.Requires) == 0 {
			return fmt.Errorf("命令类条目必须标注 requires（所需运行环境）")
		}
		for _, e := range in.Env {
			if !envKeyRe.MatchString(e.Key) {
				return fmt.Errorf("环境变量名无效：%s", e.Key)
			}
		}
	default:
		return fmt.Errorf("MCP 的 install.type 只能是 remote 或 command")
	}
	return nil
}

var (
	builtinOnce  sync.Once
	builtinItems []catalogItem
	builtinErr   error
)

// loadBuiltinCatalog 解析内嵌清单（只解析一次）。
func loadBuiltinCatalog() ([]catalogItem, error) {
	builtinOnce.Do(func() {
		for _, raw := range [][]byte{catalogSkillsJSON, catalogMCPJSON, catalogPersonasJSON, catalogAssistantsJSON} {
			var list []catalogItem
			if err := json.Unmarshal(raw, &list); err != nil {
				builtinErr = err
				return
			}
			builtinItems = append(builtinItems, list...)
		}
	})
	return builtinItems, builtinErr
}

// catalogEntry 是合并后的条目：来源（内置 / 自定义）、是否被隐藏。
type catalogEntry struct {
	catalogItem
	Origin string // builtin | custom
	Hidden bool
}

// loadCatalog 合并内置清单与数据库里的自定义条目、隐藏标记。includeHidden 为真时保留被隐藏的（管理端用）。
func (s *Server) loadCatalog(ctx context.Context, kind string, includeHidden bool) ([]catalogEntry, error) {
	base, err := loadBuiltinCatalog()
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	var custom []catalogItem
	rows, err := s.DB.Query(ctx, `SELECT id, data, hidden, builtin FROM catalog_items ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	customHidden := map[string]bool{}
	for rows.Next() {
		var id string
		var data []byte
		var h, builtin bool
		if rows.Scan(&id, &data, &h, &builtin) != nil {
			continue
		}
		if builtin {
			if h {
				hidden[id] = true
			}
			continue
		}
		var it catalogItem
		if json.Unmarshal(data, &it) == nil && it.ID == id {
			custom = append(custom, it)
			if h {
				customHidden[id] = true
			}
		}
	}
	var out []catalogEntry
	for _, it := range base {
		if kind != "" && it.Kind != kind {
			continue
		}
		if hidden[it.ID] && !includeHidden {
			continue
		}
		out = append(out, catalogEntry{catalogItem: it, Origin: "builtin", Hidden: hidden[it.ID]})
	}
	for _, it := range custom {
		if kind != "" && it.Kind != kind {
			continue
		}
		if customHidden[it.ID] && !includeHidden {
			continue
		}
		out = append(out, catalogEntry{catalogItem: it, Origin: "custom", Hidden: customHidden[it.ID]})
	}
	return out, nil
}

func (s *Server) findCatalogItem(ctx context.Context, kind, id string) (*catalogEntry, error) {
	list, err := s.loadCatalog(ctx, kind, false)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

type installedRef struct {
	ID    string
	Scope string
}

// installedMap 返回当前用户可见范围内由目录安装的条目：目录 id → 已安装记录（个人优先于组织、平台）。
func (s *Server) installedMap(ctx context.Context, kind, uid, orgID string) map[string]installedRef {
	out := map[string]installedRef{}
	rank := map[string]int{"user": 0, "org": 1, "platform": 2}
	var q string
	if kind == "skill" {
		q = `SELECT catalog_id, id::text, scope FROM skills WHERE catalog_id IS NOT NULL AND ((scope='user' AND owner_id=$1) OR (scope='org' AND org_id=$2) OR scope='platform')`
	} else {
		q = `SELECT catalog_id, id::text, scope FROM mcp_installs WHERE catalog_id IS NOT NULL AND (owner_id=$1 OR (scope='org' AND org_id=$2))`
	}
	rows, err := s.DB.Query(ctx, q, uid, orgID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var cid, id, scope string
		if rows.Scan(&cid, &id, &scope) != nil {
			continue
		}
		if old, ok := out[cid]; !ok || rank[scope] < rank[old.Scope] {
			out[cid] = installedRef{ID: id, Scope: scope}
		}
	}
	return out
}

// itemJSON 生成返回给客户端的条目：附加 installed / installable 等派生字段。
func itemJSON(e catalogEntry, inst map[string]installedRef, admin bool) map[string]any {
	m := map[string]any{
		"id": e.ID, "kind": e.Kind, "name": e.Name, "description": e.Description, "category": e.Category,
		"tags": orEmpty(e.Tags), "author": e.Author, "homepage": e.Homepage, "license": e.License, "licenseNote": e.LicenseNote,
		"source": sourceJSON(e.Source), "installType": e.Install.Type, "origin": e.Origin,
	}
	installable, reason := e.installable()
	m["installable"] = installable
	if reason != "" {
		m["unsupportedReason"] = reason
	}
	m["licenseUnknown"] = e.License == licenseUnknown
	if e.Persona != nil {
		m["persona"] = e.Persona
		m["instructions"] = personaPreview(e.Name, *e.Persona, e.Sample)
		m["sample"] = orEmpty(e.Sample)
	}
	if e.Assistant != nil {
		m["assistant"] = e.Assistant
	}
	switch e.Install.Type {
	case "remote":
		m["install"] = map[string]any{"type": "remote", "transport": e.Install.Transport, "url": e.Install.URL, "auth": e.Install.Auth, "params": orEmpty(e.Install.Params), "headers": e.Install.Headers}
	case "command":
		m["install"] = map[string]any{"type": "command", "command": e.Install.Command, "args": orEmpty(e.Install.Args), "env": orEmpty(e.Install.Env), "requires": orEmpty(e.Install.Requires)}
		m["requires"] = orEmpty(e.Install.Requires)
	}
	if r, ok := inst[e.ID]; ok {
		m["installed"] = true
		m["installedId"] = r.ID
		m["installedScope"] = r.Scope
	} else {
		m["installed"] = false
	}
	if admin {
		m["hidden"] = e.Hidden
	}
	return m
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func sourceJSON(s catalogSource) map[string]any {
	u := s.URL
	if u == "" && s.Repo != "" {
		u = "https://github.com/" + s.Repo
		if s.Ref != "" && s.Path != "" {
			u += "/tree/" + s.Ref + "/" + s.Path
		}
	}
	return map[string]any{"repo": s.Repo, "path": s.Path, "ref": s.Ref, "url": u}
}

// installable 说明这个条目在当前版本能不能直接安装；不能时给出面向用户的原因。
func (e catalogEntry) installable() (bool, string) {
	switch e.Install.Type {
	case "skill-dir", "skill-md", "persona", "assistant":
		return true, ""
	case "remote":
		if e.Install.Auth == "oauth" {
			return false, "该服务需要 OAuth 登录授权，Lunaris 目前只支持令牌 / 密钥方式的远程连接"
		}
		return true, ""
	case "command":
		return false, "需要在本机或沙箱里运行命令（" + strings.Join(e.Install.Requires, "、") + "），当前版本不支持从市场安装；可在桌面客户端本机配置"
	}
	return false, "不支持的安装方式"
}

// ---------- 列表 / 搜索 ----------

func catalogMatch(e catalogEntry, words []string) (bool, int) {
	hay := strings.ToLower(strings.Join(append([]string{e.ID, e.Name, e.Description, e.Author, e.Source.Repo, e.Category}, e.Tags...), " "))
	name := strings.ToLower(e.Name + " " + e.ID)
	score := 1
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false, 0
		}
		if strings.Contains(name, w) {
			score = 0
		}
	}
	return true, score
}

func sourceKey(e catalogEntry) string {
	if e.Source.Repo != "" {
		return e.Source.Repo
	}
	return "hosted"
}

func (s *Server) listCatalog(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := claimsOf(r)
		all, err := s.loadCatalog(r.Context(), kind, false)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		all = localCatalog(w, all)
		inst := s.installedMap(r.Context(), kind, c.UserID, c.OrgID)
		q := r.URL.Query()
		words := strings.Fields(strings.ToLower(q.Get("q")))
		cat, src, lic := q.Get("category"), q.Get("source"), q.Get("license")
		instF, canF := q.Get("installed"), q.Get("installable")
		type scored struct {
			e     catalogEntry
			score int
			idx   int
		}
		var matched []scored
		catCount, srcCount, licCount := map[string]int{}, map[string]int{}, map[string]int{}
		for i, e := range all {
			ok, sc := catalogMatch(e, words)
			if !ok {
				continue
			}
			can, _ := e.installable()
			_, isInst := inst[e.ID]
			if instF != "" && (instF == "true") != isInst || canF != "" && (canF == "true") != can {
				continue
			}
			// 分面统计：在搜索词范围内、不受分类 / 来源 / 许可证筛选影响，便于切换
			catCount[e.Category]++
			srcCount[sourceKey(e)]++
			licCount[e.License]++
			if cat != "" && e.Category != cat || src != "" && sourceKey(e) != src || lic != "" && e.License != lic {
				continue
			}
			matched = append(matched, scored{e, sc, i})
		}
		sort.SliceStable(matched, func(i, j int) bool { return matched[i].score < matched[j].score })
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("pageSize"))
		if page < 1 {
			page = 1
		}
		if size < 1 {
			size = 24
		}
		if size > 100 {
			size = 100
		}
		total := len(matched)
		from := min((page-1)*size, total)
		to := min(from+size, total)
		data := make([]map[string]any, 0, to-from)
		for _, m := range matched[from:to] {
			it := itemJSON(m.e, inst, false)
			if why, ok := it["unsupportedReason"].(string); ok {
				it["unsupportedReason"] = i18n.For(w, why)
			}
			data = append(data, it)
		}
		cats := []map[string]any{}
		for _, ct := range catalogCategories {
			if catCount[ct.ID] > 0 {
				cats = append(cats, map[string]any{"id": ct.ID, "name": catalogText(w, ct.Name), "count": catCount[ct.ID]})
			}
		}
		srcs := []map[string]any{}
		for _, k := range sortedKeys(srcCount) {
			srcs = append(srcs, map[string]any{"id": k, "count": srcCount[k]})
		}
		lics := []map[string]any{}
		for _, k := range sortedKeys(licCount) {
			lics = append(lics, map[string]any{"id": k, "count": licCount[k]})
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data, "total": total, "page": page, "pageSize": size,
			"facets": map[string]any{"categories": cats, "sources": srcs, "licenses": lics}})
	}
}

func sortedKeys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
