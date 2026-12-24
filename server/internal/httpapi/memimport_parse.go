package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/zstd"
)

// 记忆迁移的解析部分：把上传的文件 / 粘贴的文本识别成“记忆、项目、助手指令、对话”四类候选条目。
// 原则：宽容解析——未知字段忽略、坏行跳过并计数、不认识的文件跳过并提示；全程不联网、不记录正文。
// 各家格式的核实情况见 api/CHANGES.md 第 70 节。

// 识别出的来源格式
const (
	fmtChatGPT    = "chatgpt_export"
	fmtClaude     = "claude_export"
	fmtClaudeCode = "claude_code_jsonl"
	fmtCodex      = "codex_jsonl"
	fmtText       = "text"
	fmtMarkdown   = "markdown"
)

// 记忆来源标签（memories.source / chats.source / projects.source）
var importSources = map[string]bool{"chatgpt": true, "claude": true, "gemini": true, "claude_code": true, "codex": true, "other": true}

// importLimitsT 是导入的各项上限；做成变量只是为了让测试能调小。
type importLimitsT struct {
	Upload       int64 // 单次上传（全部文件合计）
	ZipEntries   int   // zip 条目数
	ZipTotal     int64 // zip 解压后合计
	ZipFile      int64 // zip 内单文件解压后
	ZstOut       int64 // 单个 .zst 解压后
	Memories     int   // 记忆候选条数
	MemoryLen    int   // 单条记忆字符数
	Chats        int   // 对话 / 会话数
	ChatMessages int   // 单个对话的消息数
	MessageLen   int   // 单条消息字符数（超出截断）
	ToolBrief    int   // 工具调用摘要保留的字符数
	TotalText    int   // 解析结果的正文总字符数
	FileText     int   // 单个知识库文件的文本大小（字节）
	ProjectFiles int   // 单个项目的知识库文件数
	SyncParse    int64 // 不超过它的上传同步解析，超过的转后台
}

var importLimits = importLimitsT{
	Upload: 50 << 20, ZipEntries: 10000, ZipTotal: 200 << 20, ZipFile: 60 << 20, ZstOut: 100 << 20,
	Memories: 2000, MemoryLen: memItemMaxLen, Chats: 5000, ChatMessages: 2000, MessageLen: 20000, ToolBrief: 200,
	TotalText: 40 << 20, FileText: 2 << 20, ProjectFiles: 200, SyncParse: 4 << 20,
}

// ---------- 解析结果 ----------

type impMemory struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Source    string `json:"source"`
	Category  string `json:"category"`
	Origin    string `json:"origin,omitempty"` // 出自哪个文件 / 哪段（只是文件名，不含内容）
	Duplicate bool   `json:"duplicate,omitempty"`
	Sensitive string `json:"sensitive,omitempty"`
}

type impFile struct {
	Name    string `json:"name"`
	Size    int    `json:"size"`
	Text    string `json:"text,omitempty"`
	Skipped string `json:"skipped,omitempty"` // 非空表示不会导入及原因
}

type impProject struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"` // project（网页版项目）| code（按目录归组的编码会话）
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	Instructions string    `json:"instructions,omitempty"`
	Source       string    `json:"source"`
	Cwd          string    `json:"cwd,omitempty"`
	Files        []impFile `json:"files,omitempty"`
	Starter      bool      `json:"starter,omitempty"` // Claude 自带的示例项目，默认不勾选
	key          string
}

type impAssistant struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
	Source       string `json:"source"`
	Origin       string `json:"origin,omitempty"`
}

type impMsg struct {
	Role string     `json:"role"` // user | assistant
	Text string     `json:"text"`
	At   *time.Time `json:"at,omitempty"`
}

type impChat struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // chat（网页对话）| session（Claude Code / Codex 会话）
	Title      string     `json:"title"`
	Source     string     `json:"source"`
	ProjectRef string     `json:"projectRef,omitempty"`
	Cwd        string     `json:"cwd,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
	Truncated  bool       `json:"truncated,omitempty"`
	Messages   []impMsg   `json:"messages"`
	key        string
}

type impStats struct {
	Memories   int `json:"memories"`
	Projects   int `json:"projects"`
	Assistants int `json:"assistants"`
	Chats      int `json:"chats"`    // 网页对话
	Sessions   int `json:"sessions"` // Claude Code / Codex 会话
	Messages   int `json:"messages"`
	Files      int `json:"files"`        // 可导入的知识库文件
	SkipFiles  int `json:"skippedFiles"` // 跳过的文件（二进制、过大、不认识）
	BadLines   int `json:"badLines"`     // 跳过的坏行 / 坏条目
}

type importParsed struct {
	Formats    []string       `json:"formats"`
	Stats      impStats       `json:"stats"`
	Memories   []impMemory    `json:"memories"`
	Projects   []impProject   `json:"projects"`
	Assistants []impAssistant `json:"assistants"`
	Chats      []impChat      `json:"chats"`
	Warnings   []string       `json:"warnings"`
	Skipped    []impFile      `json:"skippedFiles"`

	textBudget int
	seq        map[string]int
	fmts       map[string]bool
	sessions   map[string]*impChat // Claude Code 按 sessionId 合并（同一会话可能分在多个文件）
	codeProj   map[string]string   // cwd → 项目 ID
	pendingIns []pendingInstr      // 等会话归组完再挂到项目上的 CLAUDE.md / AGENTS.md
	warned     map[string]bool
}

type pendingInstr struct {
	path, text, source string
}

func newImportParsed() *importParsed {
	return &importParsed{Formats: []string{}, Memories: []impMemory{}, Projects: []impProject{}, Assistants: []impAssistant{}, Chats: []impChat{},
		Warnings: []string{}, Skipped: []impFile{}, textBudget: importLimits.TotalText, seq: map[string]int{}, fmts: map[string]bool{},
		sessions: map[string]*impChat{}, codeProj: map[string]string{}, warned: map[string]bool{}}
}

func (p *importParsed) nextID(prefix string) string {
	p.seq[prefix]++
	return prefix + strconv.Itoa(p.seq[prefix])
}

func (p *importParsed) warn(msg string) {
	if !p.warned[msg] && len(p.Warnings) < 50 {
		p.warned[msg] = true
		p.Warnings = append(p.Warnings, msg)
	}
}

func (p *importParsed) format(f string) {
	if !p.fmts[f] {
		p.fmts[f] = true
		p.Formats = append(p.Formats, f)
	}
}

func (p *importParsed) skip(name string, size int, reason string) {
	p.Stats.SkipFiles++
	if len(p.Skipped) < 200 {
		p.Skipped = append(p.Skipped, impFile{Name: trunc(name, 200), Size: size, Skipped: reason})
	}
}

// clip 截断单条消息，并扣减总正文预算；预算耗尽返回 ok=false。
func (p *importParsed) clip(s string, n int) (out string, cut bool, ok bool) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if p.textBudget <= 0 {
		return "", false, false
	}
	r := []rune(s)
	if len(r) > n {
		s, cut = string(r[:n])+"\n…（已截断）", true
	}
	p.textBudget -= len(s)
	return s, cut, true
}

func (p *importParsed) addMemory(text, source, origin string) {
	for _, ln := range splitImportMemoryLines(text) {
		if len(p.Memories) >= importLimits.Memories {
			p.warn(fmt.Sprintf("记忆条目超过 %d 条，其余已忽略", importLimits.Memories))
			return
		}
		t := trunc(ln, importLimits.MemoryLen)
		p.Memories = append(p.Memories, impMemory{ID: p.nextID("m"), Text: t, Source: source, Category: memoryCategory(t), Origin: trunc(origin, 120)})
	}
}

// addChat 追加一个对话；返回 false 表示已达上限。
func (p *importParsed) addChat(c *impChat) bool {
	if len(c.Messages) == 0 {
		return true
	}
	if len(p.Chats) >= importLimits.Chats {
		p.warn(fmt.Sprintf("对话 / 会话超过 %d 个，其余已忽略", importLimits.Chats))
		return false
	}
	if c.ID == "" {
		c.ID = p.nextID("c")
	}
	if strings.TrimSpace(c.Title) == "" {
		c.Title = trunc(firstLine(c.Messages[0].Text), 40)
	}
	c.Title = trunc(c.Title, 120)
	p.Chats = append(p.Chats, *c)
	return true
}

// appendMsg 往对话里追加一条消息：同角色相邻的合并（Claude Code 把一条回复拆成多行），超长截断，超条数截断。
func (p *importParsed) appendMsg(c *impChat, role, text string, at *time.Time) {
	text = strings.TrimSpace(text)
	if text == "" || (role != "user" && role != "assistant") {
		return
	}
	if n := len(c.Messages); n > 0 && c.Messages[n-1].Role == role {
		last := &c.Messages[n-1]
		if utf8.RuneCountInString(last.Text) >= importLimits.MessageLen {
			return
		}
		merged, cut, ok := p.clip(last.Text+"\n\n"+text, importLimits.MessageLen)
		if !ok {
			return
		}
		p.textBudget += len(last.Text)
		last.Text = merged
		c.Truncated = c.Truncated || cut
		return
	}
	if len(c.Messages) >= importLimits.ChatMessages {
		c.Truncated = true
		return
	}
	t, cut, ok := p.clip(text, importLimits.MessageLen)
	if !ok {
		p.warn("解析出的内容总量超过上限，后面的消息已忽略")
		return
	}
	c.Truncated = c.Truncated || cut
	c.Messages = append(c.Messages, impMsg{Role: role, Text: t, At: at})
}

// ---------- 入口 ----------

type importBlob struct {
	name string
	data []byte
}

// parseImport 解析上传的全部文件与粘贴文本。hint 是用户在向导里选的来源（chatgpt / claude / gemini / claude_code / codex / other），只影响纯文本的来源标签。
// 返回的 error 只用于整体拒绝（如压缩包路径穿越、压缩炸弹），单个文件的问题记在 Skipped / Warnings 里。
func parseImport(blobs []importBlob, pasted, hint string) (*importParsed, *archiveError) {
	p := newImportParsed()
	if !importSources[hint] {
		hint = "other"
	}
	if strings.TrimSpace(pasted) != "" {
		t := strings.TrimSpace(pasted)
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			p.parseFile("pasted.json", []byte(t), hint)
		} else {
			p.format(fmtText)
			p.addMemory(t, hint, "粘贴的文本")
		}
	}
	for _, b := range blobs {
		if aerr := p.parseBlob(b.name, b.data, hint, 0); aerr != nil {
			return nil, aerr
		}
	}
	p.finish()
	return p, nil
}

func (p *importParsed) parseBlob(name string, data []byte, hint string, depth int) *archiveError {
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		if depth > 0 {
			p.skip(name, len(data), "不展开压缩包里的压缩包")
			return nil
		}
		return p.parseZip(name, data, hint)
	case bytes.HasPrefix(data, []byte("PK\x05\x06")):
		p.skip(name, len(data), "空压缩包")
		return nil
	case bytes.HasPrefix(data, []byte{0x28, 0xb5, 0x2f, 0xfd}): // zstd（新版 Codex 的 rollout-*.jsonl.zst）
		out, err := io.ReadAll(io.LimitReader(zstd.NewReader(bytes.NewReader(data)), importLimits.ZstOut+1))
		if err != nil {
			p.skip(name, len(data), "zstd 文件已损坏")
			return nil
		}
		if int64(len(out)) > importLimits.ZstOut {
			return archTooLarge("%s 解压后超过 %dMB 的上限", quoteName(name), importLimits.ZstOut>>20)
		}
		p.parseFile(strings.TrimSuffix(name, ".zst"), out, hint)
		return nil
	}
	p.parseFile(name, data, hint)
	return nil
}

// parseZip 逐条校验 zip（复用 Code 压缩包导入的路径规则：拒绝 ..、绝对路径、盘符、反斜杠、控制字符、符号链接、加密），
// 边解压边累计大小并核对声明大小，防路径穿越与压缩炸弹。不写磁盘。
func (p *importParsed) parseZip(name string, data []byte, hint string) *archiveError {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return archInvalid("压缩包已损坏或格式不受支持")
	}
	if len(zr.File) > importLimits.ZipEntries {
		return archTooLarge("压缩包里的条目超过 %d 个", importLimits.ZipEntries)
	}
	var declared uint64
	for _, f := range zr.File {
		if _, _, aerr := cleanArchiveName(f.Name); aerr != nil {
			return aerr
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return archInvalid("压缩包里有符号链接（%s），出于安全不允许", quoteName(f.Name))
		}
		if f.Flags&0x1 != 0 {
			return archInvalid("不支持加密的压缩包")
		}
		declared += f.UncompressedSize64
	}
	if declared > uint64(importLimits.ZipTotal) {
		return archTooLarge("压缩包解压后总大小超过 %dMB 的上限", importLimits.ZipTotal>>20)
	}
	if declared > uint64(archiveRatioFloor) && declared > uint64(len(data))*archiveMaxRatio {
		return archInvalid("压缩包的压缩比异常（疑似压缩炸弹），已拒绝")
	}
	// 先读 conversations.json 以外的文件（projects.json 要先于对话，CLAUDE.md 要在会话归组之后再挂）
	files := append([]*zip.File(nil), zr.File...)
	sort.SliceStable(files, func(i, j int) bool { return zipOrder(files[i].Name) < zipOrder(files[j].Name) })
	var total int64
	for _, f := range files {
		clean, skip, _ := cleanArchiveName(f.Name)
		if skip || f.Mode().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !f.Mode().IsRegular() {
			return archInvalid("压缩包里有特殊文件（%s），出于安全不允许", quoteName(f.Name))
		}
		if !importInteresting(clean) {
			p.skip(clean, int(f.UncompressedSize64), "不是可识别的导出文件，已跳过")
			continue
		}
		if f.UncompressedSize64 > uint64(importLimits.ZipFile) {
			return archTooLarge("压缩包里的文件 %s 解压后超过 %dMB 的单文件上限", quoteName(clean), importLimits.ZipFile>>20)
		}
		rc, err := f.Open()
		if err != nil {
			return archInvalid("压缩包已损坏或格式不受支持")
		}
		size := int64(f.UncompressedSize64)
		b, err := io.ReadAll(io.LimitReader(rc, size+1))
		_ = rc.Close()
		if err != nil || int64(len(b)) != size {
			return archInvalid("压缩包里的文件 %s 已损坏或大小与声明不符", quoteName(clean))
		}
		total += size
		if total > importLimits.ZipTotal {
			return archTooLarge("压缩包解压后总大小超过 %dMB 的上限", importLimits.ZipTotal>>20)
		}
		if aerr := p.parseBlob(clean, b, hint, 1); aerr != nil {
			return aerr
		}
	}
	return nil
}

func zipOrder(name string) int {
	switch strings.ToLower(path.Base(name)) {
	case "projects.json":
		return 0
	case "claude.md", "agents.md":
		return 3
	}
	if strings.HasSuffix(strings.ToLower(name), ".md") {
		return 2
	}
	return 1
}

// importInteresting：压缩包里只读这些文件，其余（图片、音频、chat.html 等）跳过。
func importInteresting(name string) bool {
	low := strings.ToLower(name)
	for _, suf := range []string{".json", ".jsonl", ".jsonl.zst", ".md", ".markdown", ".txt"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

// parseFile 按文件名与内容识别格式。
func (p *importParsed) parseFile(name string, data []byte, hint string) {
	base := strings.ToLower(path.Base(strings.ReplaceAll(name, `\`, "/")))
	if !utf8.Valid(data) {
		if bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
			data = data[3:]
		}
		if !utf8.Valid(data) {
			p.skip(name, len(data), "不是 UTF-8 文本（二进制文件）")
			return
		}
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	switch {
	case strings.HasSuffix(base, ".jsonl"):
		p.parseJSONL(name, data, hint)
		return
	case base == "user.json" || base == "users.json" || base == "message_feedback.json" || base == "model_comparisons.json" || base == "shared_conversations.json":
		p.skip(name, len(data), "账号资料 / 反馈记录，不导入")
		return
	case strings.HasSuffix(base, ".json"):
		p.parseJSONFile(name, data, hint)
		return
	case base == "claude.md" || base == "claude.local.md":
		p.format(fmtMarkdown)
		p.pendingIns = append(p.pendingIns, pendingInstr{path: name, text: string(data), source: "claude_code"})
		return
	case base == "agents.md":
		p.format(fmtMarkdown)
		p.pendingIns = append(p.pendingIns, pendingInstr{path: name, text: string(data), source: "codex"})
		return
	case strings.HasSuffix(base, ".md") || strings.HasSuffix(base, ".markdown") || strings.HasSuffix(base, ".txt"):
		src := hint
		// Claude Code 的自动记忆：~/.claude/projects/<项目>/memory/*.md
		if strings.Contains(strings.ToLower(name), "memory/") && (hint == "other" || hint == "claude_code") {
			src = "claude_code"
		}
		p.format(fmtMarkdown)
		p.addMemory(string(data), src, path.Base(name))
		return
	}
	p.skip(name, len(data), "不是可识别的导出文件，已跳过")
}

// ---------- JSON（ChatGPT / Claude 导出） ----------

func (p *importParsed) parseJSONFile(name string, data []byte, hint string) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		p.Stats.BadLines++
		p.skip(name, len(data), "JSON 格式不正确")
		return
	}
	base := strings.ToLower(path.Base(name))
	arr, isArr := v.([]any)
	if obj, ok := v.(map[string]any); ok {
		// 单个对话对象，或 {"conversations": [...]} / {"memories": [...]}
		switch {
		case obj["mapping"] != nil || obj["chat_messages"] != nil:
			arr, isArr = []any{obj}, true
		case asArr(obj["conversations"]) != nil:
			arr, isArr = asArr(obj["conversations"]), true
		case asArr(obj["memories"]) != nil || base == "memories.json":
			p.parseMemoriesJSON(name, v, hint)
			return
		}
	}
	if !isArr {
		p.skip(name, len(data), "不是可识别的导出文件，已跳过")
		return
	}
	kind := ""
	for _, it := range arr {
		o, _ := it.(map[string]any)
		switch {
		case o == nil:
		case o["mapping"] != nil:
			kind = fmtChatGPT
		case o["chat_messages"] != nil:
			kind = fmtClaude
		case o["prompt_template"] != nil || o["docs"] != nil:
			kind = "claude_projects"
		}
		if kind != "" {
			break
		}
	}
	switch {
	case kind == fmtChatGPT:
		p.format(fmtChatGPT)
		p.parseChatGPT(arr)
	case kind == fmtClaude:
		p.format(fmtClaude)
		p.parseClaudeConversations(arr)
	case kind == "claude_projects" || base == "projects.json":
		p.format(fmtClaude)
		p.parseClaudeProjects(arr)
	case base == "memories.json":
		p.parseMemoriesJSON(name, v, hint)
	case len(arr) == 0:
		p.skip(name, len(data), "文件是空的")
	default:
		// 字符串数组 → 记忆
		strs := 0
		for _, it := range arr {
			if s, ok := it.(string); ok {
				strs++
				p.addMemory(s, hint, path.Base(name))
			}
		}
		if strs == 0 {
			p.skip(name, len(data), "不是可识别的导出文件，已跳过")
		} else {
			p.format(fmtText)
		}
	}
}

// parseMemoriesJSON 宽容读取各种“记忆”JSON：字符串数组；对象数组里的 content / text / memory / value；
// 以及键名含 memor 的字符串字段（Claude 导出里 memories.json 的确切结构待核实）。
func (p *importParsed) parseMemoriesJSON(name string, v any, hint string) {
	src := hint
	if src == "other" {
		src = "claude"
	}
	n := 0
	var walk func(x any, key string, depth int)
	walk = func(x any, key string, depth int) {
		if depth > 6 {
			return
		}
		switch t := x.(type) {
		case string:
			if key == "" || strings.Contains(strings.ToLower(key), "memor") || key == "content" || key == "text" || key == "value" {
				p.addMemory(t, src, path.Base(name))
				n++
			}
		case []any:
			for _, it := range t {
				walk(it, key, depth+1)
			}
		case map[string]any:
			for _, k := range []string{"content", "text", "memory", "value"} {
				if s, ok := t[k].(string); ok {
					p.addMemory(s, src, path.Base(name))
					n++
					return
				}
			}
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				lk := strings.ToLower(k)
				if strings.Contains(lk, "memor") {
					walk(t[k], k, depth+1)
				} else if key != "" && strings.Contains(strings.ToLower(key), "memor") {
					walk(t[k], key, depth+1) // 如 project_memories: {项目ID: "…"}
				}
			}
		}
	}
	walk(v, "", 0)
	if n == 0 {
		p.skip(name, 0, "没有在其中找到记忆条目")
		return
	}
	p.format(fmtText)
}

func asArr(v any) []any {
	a, _ := v.([]any)
	return a
}

func asStr(v any) string {
	s, _ := v.(string)
	return s
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// asTime 解析 ISO 字符串或 Unix 秒（可带小数，ChatGPT 的 create_time）。
func asTime(v any) *time.Time {
	var t time.Time
	switch x := v.(type) {
	case string:
		var err error
		if t, err = time.Parse(time.RFC3339Nano, x); err != nil {
			return nil
		}
	case json.Number:
		f, err := x.Float64()
		if err != nil || f <= 0 {
			return nil
		}
		t = time.Unix(int64(f), int64((f-float64(int64(f)))*1e9))
	case float64:
		if x <= 0 {
			return nil
		}
		t = time.Unix(int64(x), int64((x-float64(int64(x)))*1e9))
	default:
		return nil
	}
	if t.Year() < 2000 || t.After(time.Now().Add(48*time.Hour)) {
		return nil
	}
	t = t.UTC()
	return &t
}

// parseChatGPT：conversations.json 是对话数组；每个对话的 mapping 是节点树（id → {message, parent, children}），
// current_node 是当前分支的叶子。沿 parent 从叶子走回根再反转，即为界面上看到的那条线（编辑 / 重新生成的旁支丢弃）。
func (p *importParsed) parseChatGPT(arr []any) {
	projects := map[string]string{} // gizmo_id → 项目 ID
	for _, it := range arr {
		o := asMap(it)
		mapping := asMap(o["mapping"])
		if mapping == nil {
			p.Stats.BadLines++
			continue
		}
		c := &impChat{Kind: "chat", Source: "chatgpt", Title: asStr(o["title"]), CreatedAt: asTime(o["create_time"]), UpdatedAt: asTime(o["update_time"])}
		leaf := asStr(o["current_node"])
		if mapping[leaf] == nil {
			leaf = chatgptFallbackLeaf(mapping)
		}
		// 自定义指令节点通常是隐藏的旁支，不在当前分支上：单独扫描全部节点（字段名待核实）
		nodeIDs := make([]string, 0, len(mapping))
		for id := range mapping {
			nodeIDs = append(nodeIDs, id)
		}
		sort.Strings(nodeIDs)
		for _, id := range nodeIDs {
			content := asMap(asMap(asMap(mapping[id])["message"])["content"])
			if asStr(content["content_type"]) == "user_editable_context" {
				for _, k := range []string{"user_profile", "user_instructions"} {
					if s := asStr(content[k]); strings.TrimSpace(s) != "" {
						p.addMemory(s, "chatgpt", "ChatGPT 自定义指令")
					}
				}
			}
		}
		var chain []map[string]any
		seen := map[string]bool{}
		for id := leaf; id != "" && !seen[id] && len(seen) < 100000; {
			seen[id] = true
			n := asMap(mapping[id])
			if n == nil {
				break
			}
			chain = append(chain, n)
			id = asStr(n["parent"])
		}
		for i := len(chain) - 1; i >= 0; i-- {
			m := asMap(chain[i]["message"])
			if m == nil {
				continue
			}
			role := asStr(asMap(m["author"])["role"])
			content := asMap(m["content"])
			ctype := asStr(content["content_type"])
			if md := asMap(m["metadata"]); md != nil && md["is_visually_hidden_from_conversation"] == true {
				continue
			}
			switch ctype {
			case "text", "multimodal_text", "code", "":
			default: // thoughts、tether_browsing_display、execution_output 等不导入
				continue
			}
			var parts []string
			for _, part := range asArr(content["parts"]) {
				switch x := part.(type) {
				case string:
					parts = append(parts, x)
				case map[string]any:
					if t := asStr(x["text"]); t != "" {
						parts = append(parts, t)
					} else if ct := asStr(x["content_type"]); ct != "" {
						parts = append(parts, "（附件："+ct+"）")
					}
				}
			}
			if ctype == "code" && len(parts) == 0 {
				parts = append(parts, asStr(content["text"]))
			}
			if role == "user" || role == "assistant" {
				p.appendMsg(c, role, strings.Join(parts, "\n"), asTime(m["create_time"]))
			}
		}
		// ChatGPT 项目里的对话：gizmo_type=snorlax / gizmo_id 以 g-p- 开头（待核实）；导出里没有项目名称与指令（待核实）
		if gid := asStr(o["gizmo_id"]); gid != "" && (asStr(o["gizmo_type"]) == "snorlax" || strings.HasPrefix(gid, "g-p-")) {
			pid, ok := projects[gid]
			if !ok {
				pid = p.nextID("p")
				projects[gid] = pid
				short := strings.TrimPrefix(gid, "g-p-")
				if len(short) > 8 {
					short = short[:8]
				}
				p.Projects = append(p.Projects, impProject{ID: pid, Kind: "project", Name: "ChatGPT 项目 " + short, Source: "chatgpt",
					Description: "从 ChatGPT 导入；导出文件里没有项目名称与指令，可在导入前改名"})
			}
			c.ProjectRef = pid
		}
		if !p.addChat(c) {
			return
		}
	}
}

func chatgptFallbackLeaf(mapping map[string]any) string {
	best, bestT := "", -1.0
	for id, nv := range mapping {
		n := asMap(nv)
		if len(asArr(n["children"])) != 0 {
			continue
		}
		t := 0.0
		if tm := asTime(asMap(n["message"])["create_time"]); tm != nil {
			t = float64(tm.UnixNano())
		}
		if t > bestT || (t == bestT && id > best) {
			best, bestT = id, t
		}
	}
	return best
}

// parseClaudeConversations：conversations.json 是对话数组：uuid、name、created_at、updated_at、chat_messages[]；
// 消息有 sender（human / assistant）、text、content[]（text / thinking / tool_use / tool_result 块）、attachments[] / files[]（file_name）。
// 导出里的对话没有项目归属字段（社区反馈，待核实），因此一律作为独立对话。
func (p *importParsed) parseClaudeConversations(arr []any) {
	for _, it := range arr {
		o := asMap(it)
		if o == nil || o["chat_messages"] == nil {
			p.Stats.BadLines++
			continue
		}
		c := &impChat{Kind: "chat", Source: "claude", Title: asStr(o["name"]), CreatedAt: asTime(o["created_at"]), UpdatedAt: asTime(o["updated_at"])}
		for _, mv := range asArr(o["chat_messages"]) {
			m := asMap(mv)
			if m == nil {
				p.Stats.BadLines++
				continue
			}
			role := ""
			switch asStr(m["sender"]) {
			case "human":
				role = "user"
			case "assistant":
				role = "assistant"
			default:
				continue
			}
			var sb strings.Builder
			blocks := asArr(m["content"])
			for _, bv := range blocks {
				b := asMap(bv)
				switch asStr(b["type"]) {
				case "text":
					sb.WriteString(asStr(b["text"]))
					sb.WriteString("\n")
				case "tool_use":
					fmt.Fprintf(&sb, "[工具：%s]\n", trunc(asStr(b["name"]), 60))
				}
			}
			if len(blocks) == 0 {
				sb.WriteString(asStr(m["text"]))
			}
			var names []string
			for _, k := range []string{"attachments", "files"} {
				for _, av := range asArr(m[k]) {
					if fn := asStr(asMap(av)["file_name"]); fn != "" {
						names = append(names, trunc(fn, 80))
					}
				}
			}
			if len(names) > 0 {
				fmt.Fprintf(&sb, "\n（附件：%s）", strings.Join(names, "、"))
			}
			p.appendMsg(c, role, sb.String(), asTime(m["created_at"]))
		}
		if !p.addChat(c) {
			return
		}
	}
}

// parseClaudeProjects：projects.json 是项目数组：uuid、name、description、prompt_template（项目指令）、docs[]（filename、content）、is_starter_project。
func (p *importParsed) parseClaudeProjects(arr []any) {
	for _, it := range arr {
		o := asMap(it)
		if o == nil || strings.TrimSpace(asStr(o["name"])) == "" {
			p.Stats.BadLines++
			continue
		}
		pr := impProject{ID: p.nextID("p"), Kind: "project", Name: trunc(asStr(o["name"]), 100), Source: "claude",
			Description: trunc(asStr(o["description"]), 1000), Starter: o["is_starter_project"] == true}
		pr.Instructions, _, _ = p.clip(asStr(o["prompt_template"]), 20000)
		for _, dv := range asArr(o["docs"]) {
			d := asMap(dv)
			fn := cleanRelPath(asStr(d["filename"]))
			if fn == "" {
				fn = "文档.md"
			}
			p.addProjectFile(&pr, fn, asStr(d["content"]))
		}
		p.Projects = append(p.Projects, pr)
	}
}

func (p *importParsed) addProjectFile(pr *impProject, name, text string) {
	if len(pr.Files) >= importLimits.ProjectFiles {
		pr.Files = append(pr.Files[:importLimits.ProjectFiles], impFile{Name: "…", Skipped: "文件过多，其余已忽略"})
		return
	}
	f := impFile{Name: trunc(name, 200), Size: len(text)}
	switch {
	case len(text) > importLimits.FileText:
		f.Skipped = fmt.Sprintf("超过 %dMB，未导入", importLimits.FileText>>20)
	case !utf8.ValidString(text):
		f.Skipped = "不是文本文件，未导入"
	case p.textBudget < len(text):
		f.Skipped = "内容总量超过上限，未导入"
	default:
		f.Text = text
		p.textBudget -= len(text)
	}
	pr.Files = append(pr.Files, f)
}

// ---------- JSONL（Claude Code / Codex） ----------

func (p *importParsed) parseJSONL(name string, data []byte, hint string) {
	kind := ""
	lines := bytes.Split(data, []byte("\n"))
	for i, ln := range lines {
		if i > 50 || kind != "" {
			break
		}
		var o map[string]any
		if json.Unmarshal(bytes.TrimSpace(ln), &o) != nil {
			continue
		}
		t := asStr(o["type"])
		switch {
		case o["sessionId"] != nil && (t == "user" || t == "assistant" || t == "summary" || t == "system"), t == "summary" && o["leafUuid"] != nil:
			kind = fmtClaudeCode
		case o["payload"] != nil && (t == "session_meta" || t == "response_item" || t == "turn_context" || t == "event_msg"):
			kind = fmtCodex
		case o["record_type"] != nil || (o["instructions"] != nil && o["id"] != nil) || (t == "message" && o["role"] != nil):
			kind = fmtCodex // 早期 Codex rollout（首行 {id, timestamp, instructions}，之后直接是 response item；待核实）
		}
	}
	switch kind {
	case fmtClaudeCode:
		p.format(fmtClaudeCode)
		p.parseClaudeCode(name, lines)
	case fmtCodex:
		p.format(fmtCodex)
		p.parseCodex(name, lines)
	default:
		p.skip(name, len(data), "不是 Claude Code 或 Codex 的会话记录")
	}
}

var (
	sysReminderRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	ccSkipPrefix  = []string{"<command-", "<local-command", "Caveat: The messages below", "<bash-", "<user-prompt-submit-hook>", "[Request interrupted"}
)

// parseClaudeCode：每行一个 JSON：type（user / assistant / summary / system / 其它内部类型）、sessionId、cwd、timestamp、uuid、parentUuid、
// isSidechain（子代理）、isMeta（命令回显等）、message{role, content: 字符串 | [{type: text|tool_use|tool_result|thinking|image}]}。
// 只取用户与助手的文字；tool_result（工具原始输出）跳过，tool_use 只留“[工具：名称] 参数摘要”。
func (p *importParsed) parseClaudeCode(name string, lines [][]byte) {
	var order []string
	uuidSess := map[string]string{}
	pendingTitle := ""
	for _, ln := range lines {
		ln = bytes.TrimSpace(ln)
		if len(ln) == 0 {
			continue
		}
		var o map[string]any
		if json.Unmarshal(ln, &o) != nil {
			p.Stats.BadLines++
			continue
		}
		t := asStr(o["type"])
		if t == "summary" { // 摘要行没有 sessionId，用 leafUuid 找到所属会话；找不到就归到本文件最后一个会话
			sid := uuidSess[asStr(o["leafUuid"])]
			if sid == "" && len(order) > 0 {
				sid = order[len(order)-1]
			}
			if c := p.sessions[sid]; c != nil && strings.TrimSpace(asStr(o["summary"])) != "" {
				c.Title = asStr(o["summary"])
			} else if s := asStr(o["summary"]); s != "" {
				pendingTitle = s
			}
			continue
		}
		sid := asStr(o["sessionId"])
		if sid == "" {
			sid = "file:" + name
		}
		c := p.sessions[sid]
		if c == nil {
			if len(p.sessions) >= importLimits.Chats {
				continue
			}
			c = &impChat{Kind: "session", Source: "claude_code", key: sid}
			p.sessions[sid] = c
			order = append(order, sid)
		}
		if pendingTitle != "" && c.Title == "" {
			c.Title, pendingTitle = pendingTitle, ""
		}
		if u := asStr(o["uuid"]); u != "" {
			uuidSess[u] = sid
		}
		if t != "user" && t != "assistant" {
			continue
		}
		if c.Cwd == "" {
			c.Cwd = asStr(o["cwd"])
		}
		at := asTime(o["timestamp"])
		if at != nil {
			if c.CreatedAt == nil || at.Before(*c.CreatedAt) {
				c.CreatedAt = at
			}
			if c.UpdatedAt == nil || at.After(*c.UpdatedAt) {
				c.UpdatedAt = at
			}
		}
		if o["isSidechain"] == true || o["isMeta"] == true || o["isCompactSummary"] == true {
			continue
		}
		msg := asMap(o["message"])
		var sb strings.Builder
		switch content := msg["content"].(type) {
		case string:
			sb.WriteString(content)
		case []any:
			for _, bv := range content {
				b := asMap(bv)
				switch asStr(b["type"]) {
				case "text":
					sb.WriteString(asStr(b["text"]))
					sb.WriteString("\n")
				case "tool_use":
					fmt.Fprintf(&sb, "[工具：%s] %s\n", trunc(asStr(b["name"]), 60), toolBrief(b["input"]))
				}
			}
		}
		text := strings.TrimSpace(sysReminderRe.ReplaceAllString(sb.String(), ""))
		if t == "user" {
			skip := false
			for _, pre := range ccSkipPrefix {
				if strings.HasPrefix(text, pre) {
					skip = true
				}
			}
			if skip {
				continue
			}
		}
		p.appendMsg(c, t, text, at)
	}
}

// toolBrief 把工具参数压成一行摘要，只保留前 N 个字符。
func toolBrief(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return trunc(strings.Join(strings.Fields(string(b)), " "), importLimits.ToolBrief)
}

var codexSkipPrefix = []string{"<environment_context>", "<user_instructions>", "<recommended_plugins>", "<turn_aborted>", "<image", "</image>", "<permissions", "<collaboration_mode>", "<skills_instructions>"}
var agentsInsRe = regexp.MustCompile(`(?s)<INSTRUCTIONS>\s*(.*?)\s*</INSTRUCTIONS>`)

// parseCodex：新版每行 {timestamp, type, payload}：session_meta（id、cwd、timestamp…）、turn_context（cwd、model…）、
// response_item（payload.type=message 时 role=user/assistant/developer，content=[{type: input_text|output_text, text}]；
// function_call / custom_tool_call 及其输出、reasoning）、event_msg（界面事件，与 response_item 重复）。
// 用户消息里注入的环境信息、AGENTS.md（“# AGENTS.md instructions for …”）不当作对话；AGENTS.md 提取为项目指令。
func (p *importParsed) parseCodex(name string, lines [][]byte) {
	c := &impChat{Kind: "session", Source: "codex", key: "codex:" + name}
	var evUser, evAgent []impMsg // 没有 response_item 消息时退回 event_msg
	hasItems := false
	for _, ln := range lines {
		ln = bytes.TrimSpace(ln)
		if len(ln) == 0 {
			continue
		}
		var o map[string]any
		if json.Unmarshal(ln, &o) != nil {
			p.Stats.BadLines++
			continue
		}
		at := asTime(o["timestamp"])
		t := asStr(o["type"])
		pl := asMap(o["payload"])
		if pl == nil && (t == "message" || t == "function_call") { // 早期格式：没有 payload 包装
			pl, t = o, "response_item"
		}
		if pl == nil && o["instructions"] != nil && o["id"] != nil { // 早期格式首行
			if c.CreatedAt == nil {
				c.CreatedAt = at
			}
			continue
		}
		if at != nil {
			if c.CreatedAt == nil || at.Before(*c.CreatedAt) {
				c.CreatedAt = at
			}
			if c.UpdatedAt == nil || at.After(*c.UpdatedAt) {
				c.UpdatedAt = at
			}
		}
		switch t {
		case "session_meta":
			if cwd := asStr(pl["cwd"]); cwd != "" {
				c.Cwd = cwd
			}
			if id := asStr(pl["id"]); id != "" {
				c.key = "codex:" + id
			}
		case "turn_context":
			if c.Cwd == "" {
				c.Cwd = asStr(pl["cwd"])
			}
		case "event_msg":
			switch asStr(pl["type"]) {
			case "user_message":
				evUser = append(evUser, impMsg{Role: "user", Text: asStr(pl["message"]), At: at})
			case "agent_message":
				evAgent = append(evAgent, impMsg{Role: "assistant", Text: asStr(pl["message"]), At: at})
			}
		case "response_item":
			switch asStr(pl["type"]) {
			case "message":
				role := asStr(pl["role"])
				if role != "user" && role != "assistant" {
					continue
				}
				var parts []string
				for _, bv := range asArr(pl["content"]) {
					b := asMap(bv)
					txt := asStr(b["text"])
					if txt == "" {
						continue
					}
					if role == "user" {
						tt := strings.TrimSpace(txt)
						if strings.HasPrefix(tt, "# AGENTS.md instructions") {
							ins := tt
							if m := agentsInsRe.FindStringSubmatch(tt); m != nil {
								ins = m[1]
							} else if i := strings.Index(tt, "\n"); i > 0 {
								ins = tt[i+1:]
							}
							p.pendingIns = append(p.pendingIns, pendingInstr{path: "codex-session:" + c.key, text: ins, source: "codex"})
							continue
						}
						skip := false
						for _, pre := range codexSkipPrefix {
							if strings.HasPrefix(tt, pre) {
								skip = true
							}
						}
						if skip {
							continue
						}
					}
					parts = append(parts, txt)
				}
				if len(parts) > 0 {
					hasItems = true
					p.appendMsg(c, role, strings.Join(parts, "\n"), at)
				}
			case "function_call", "custom_tool_call", "local_shell_call":
				args := pl["arguments"]
				if args == nil {
					args = pl["input"]
				}
				p.appendMsg(c, "assistant", fmt.Sprintf("[工具：%s] %s", trunc(asStr(pl["name"]), 60), toolBrief(args)), at)
			}
		}
	}
	if !hasItems {
		evs := append(evUser, evAgent...)
		sort.SliceStable(evs, func(i, j int) bool {
			if evs[i].At == nil || evs[j].At == nil {
				return false
			}
			return evs[i].At.Before(*evs[j].At)
		})
		for _, m := range evs {
			p.appendMsg(c, m.Role, m.Text, m.At)
		}
	}
	// 同一会话可能出现在多个文件（如续接），按会话 ID 去重：保留消息多的
	if old := p.sessions[c.key]; old != nil && len(old.Messages) >= len(c.Messages) {
		return
	}
	if len(p.sessions) >= importLimits.Chats {
		return
	}
	p.sessions[c.key] = c
}

// ---------- 收尾：会话归组、指令挂载、统计 ----------

func cwdBase(cwd string) string {
	s := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	if s == "" || strings.HasSuffix(s, ":") {
		return ""
	}
	return s
}

func cwdKey(cwd string) string {
	k := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	if len(k) >= 2 && k[1] == ':' { // Windows 路径不区分大小写
		k = strings.ToLower(k)
	}
	return k
}

func (p *importParsed) finish() {
	// 会话：按开始时间排序后按 cwd 归组为 Code 项目
	keys := make([]string, 0, len(p.sessions))
	for k := range p.sessions {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := p.sessions[keys[i]], p.sessions[keys[j]]
		if a.CreatedAt != nil && b.CreatedAt != nil && !a.CreatedAt.Equal(*b.CreatedAt) {
			return a.CreatedAt.Before(*b.CreatedAt)
		}
		return keys[i] < keys[j]
	})
	sessionProj := map[string]string{}
	for _, k := range keys {
		c := p.sessions[k]
		if len(c.Messages) == 0 {
			continue
		}
		if c.Cwd != "" {
			ck := cwdKey(c.Cwd)
			pid, ok := p.codeProj[ck]
			if !ok {
				name := cwdBase(c.Cwd)
				if name == "" {
					name = "未命名目录"
				}
				pid = p.nextID("p")
				p.codeProj[ck] = pid
				p.Projects = append(p.Projects, impProject{ID: pid, Kind: "code", Name: trunc(name, 100), Source: c.Source, Cwd: trunc(c.Cwd, 500), key: ck,
					Description: "从 " + sourceLabel(c.Source) + " 导入的编码会话（只读背景，不会在本机或沙箱执行）"})
			}
			c.ProjectRef = pid
			sessionProj[c.key] = pid
		}
		if !p.addChat(c) {
			break
		}
	}
	// CLAUDE.md / AGENTS.md：挂到对应的 Code 项目；全局的（~/.claude、~/.codex 下）或对不上的作为助手指令
	for _, pi := range p.pendingIns {
		text := strings.TrimSpace(pi.text)
		if text == "" {
			continue
		}
		text, _, _ = p.clip(text, 20000)
		target := ""
		if strings.HasPrefix(pi.path, "codex-session:") {
			target = sessionProj[strings.TrimPrefix(pi.path, "codex-session:")]
		} else {
			dir := path.Dir(strings.ReplaceAll(pi.path, `\`, "/"))
			parent := strings.ToLower(path.Base(dir))
			if parent != ".claude" && parent != ".codex" {
				for i := range p.Projects {
					if p.Projects[i].Kind == "code" && dir != "." && strings.EqualFold(p.Projects[i].Name, path.Base(dir)) {
						target = p.Projects[i].ID
						break
					}
				}
				if target == "" && dir == "." {
					var codes []string
					for _, pr := range p.Projects {
						if pr.Kind == "code" {
							codes = append(codes, pr.ID)
						}
					}
					if len(codes) == 1 {
						target = codes[0]
					}
				}
			}
		}
		if target != "" {
			for i := range p.Projects {
				if p.Projects[i].ID == target {
					if !strings.Contains(p.Projects[i].Instructions, text) {
						if p.Projects[i].Instructions != "" {
							p.Projects[i].Instructions += "\n\n"
						}
						p.Projects[i].Instructions += text
					}
				}
			}
			continue
		}
		dup := false
		for _, a := range p.Assistants {
			if a.Instructions == text {
				dup = true
			}
		}
		if !dup {
			name := sourceLabel(pi.source) + " 指令"
			if d := path.Base(path.Dir(strings.ReplaceAll(pi.path, `\`, "/"))); d != "." && d != ".claude" && d != ".codex" && d != "" {
				name = sourceLabel(pi.source) + " 指令（" + trunc(d, 40) + "）"
			}
			p.Assistants = append(p.Assistants, impAssistant{ID: p.nextID("a"), Name: name, Instructions: text, Source: pi.source, Origin: trunc(path.Base(pi.path), 120)})
		}
	}
	p.pendingIns = nil
	// 记忆在本批内去重
	seen := map[string]bool{}
	mems := p.Memories[:0]
	for _, m := range p.Memories {
		k := normMemory(m.Text)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		mems = append(mems, m)
	}
	p.Memories = mems
	// 统计
	p.Stats.Memories, p.Stats.Projects, p.Stats.Assistants = len(p.Memories), len(p.Projects), len(p.Assistants)
	for _, c := range p.Chats {
		if c.Kind == "session" {
			p.Stats.Sessions++
		} else {
			p.Stats.Chats++
		}
		p.Stats.Messages += len(c.Messages)
	}
	for _, pr := range p.Projects {
		for _, f := range pr.Files {
			if f.Skipped == "" {
				p.Stats.Files++
			} else {
				p.Stats.SkipFiles++
			}
		}
	}
	if p.Stats.BadLines > 0 {
		p.warn(fmt.Sprintf("有 %d 行 / 条格式不正确，已跳过", p.Stats.BadLines))
	}
}

func sourceLabel(s string) string {
	switch s {
	case "chatgpt":
		return "ChatGPT"
	case "claude":
		return "Claude"
	case "gemini":
		return "Gemini"
	case "claude_code":
		return "Claude Code"
	case "codex":
		return "Codex"
	}
	return "其他应用"
}

// ---------- 记忆文本 ----------

var (
	mdLinkRe     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	numberItemRe = regexp.MustCompile(`^\d{1,3}[.)、]\s*`)
	spaceRe      = regexp.MustCompile(`\s+`)
)

// splitImportMemoryLines 在 splitMemoryLines 的基础上去掉 Markdown 标题、分隔线、YAML 头、代码围栏，链接只留文字。
func splitImportMemoryLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") { // YAML 头（Claude Code 记忆文件）
		if i := strings.Index(text[4:], "\n---"); i >= 0 {
			text = text[4+i+4:]
		}
	}
	var out []string
	inFence := false
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		if inFence || t == "" || strings.HasPrefix(t, "#") || strings.Trim(t, "-=*_ ") == "" {
			continue
		}
		t = strings.TrimSpace(strings.TrimLeft(t, "-*•·+> \t"))
		t = strings.TrimPrefix(strings.TrimPrefix(t, "[ ] "), "[x] ")
		t = numberItemRe.ReplaceAllString(t, "")
		t = mdLinkRe.ReplaceAllString(t, "$1")
		t = strings.TrimSpace(strings.ReplaceAll(t, "**", ""))
		if utf8.RuneCountInString(t) < 2 {
			continue
		}
		out = append(out, t)
	}
	return out
}

// normMemory 是精确去重用的规范化：小写、合并空白、去掉末尾标点。
func normMemory(s string) string {
	s = strings.ToLower(spaceRe.ReplaceAllString(strings.TrimSpace(s), " "))
	return strings.TrimRight(s, "。.！!；;，, ")
}

// memorySimilar：精确相同或字符二元组 Jaccard ≥ 0.85 视为重复。
func memorySimilar(a, b string) bool {
	na, nb := normMemory(a), normMemory(b)
	if na == nb {
		return true
	}
	ga, gb := bigrams(na), bigrams(nb)
	if len(ga) < 4 || len(gb) < 4 {
		return false
	}
	inter := 0
	for g := range ga {
		if gb[g] {
			inter++
		}
	}
	return float64(inter)/float64(len(ga)+len(gb)-inter) >= 0.85
}

func bigrams(s string) map[string]bool {
	r := []rune(strings.ReplaceAll(s, " ", ""))
	out := map[string]bool{}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = true
	}
	return out
}

var (
	catPrefRe = regexp.MustCompile(`(?i)喜欢|偏好|习惯|讨厌|不喜欢|希望|风格|语气|请用|总是|prefer|like|dislike|always|never|style|tone`)
	catDevRe  = regexp.MustCompile(`(?i)代码|编程|项目|仓库|框架|函数|接口|测试|提交|部署|缩进|命名|\b(go|golang|python|rust|java|typescript|javascript|react|vue|sql|git|api|repo|lint|test|commit|docker|npm)\b`)
	catWorkRe = regexp.MustCompile(`(?i)工作|公司|职位|团队|同事|客户|会议|\b(work|job|company|team|role)\b`)
)

// memoryCategory 把记忆粗分为 preference / dev / work / personal。
func memoryCategory(s string) string {
	switch {
	case catDevRe.MatchString(s):
		return "dev"
	case catPrefRe.MatchString(s):
		return "preference"
	case catWorkRe.MatchString(s):
		return "work"
	}
	return "personal"
}
