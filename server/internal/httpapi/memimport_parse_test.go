package httpapi

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记忆迁移的解析测试：只用 testdata/memimport 下自己构造的小样例（不含真实个人数据），不需要数据库。

func mifix(t *testing.T, rel string) importBlob {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "memimport", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return importBlob{name: rel, data: b}
}

func mustParse(t *testing.T, blobs []importBlob, pasted, hint string) *importParsed {
	t.Helper()
	p, aerr := parseImport(blobs, pasted, hint)
	if aerr != nil {
		t.Fatalf("parse: %v", aerr)
	}
	return p
}

func allText(p *importParsed) string {
	var sb strings.Builder
	for _, c := range p.Chats {
		for _, m := range c.Messages {
			sb.WriteString(m.Role + ":" + m.Text + "\n")
		}
	}
	return sb.String()
}

func memTexts(p *importParsed) []string {
	var out []string
	for _, m := range p.Memories {
		out = append(out, m.Text)
	}
	return out
}

func TestMemImportChatGPT(t *testing.T) {
	p := mustParse(t, []importBlob{mifix(t, "chatgpt/conversations.json")}, "", "")
	if strings.Join(p.Formats, ",") != fmtChatGPT {
		t.Fatalf("格式: %v", p.Formats)
	}
	if p.Stats.Chats != 2 || p.Stats.Projects != 1 || p.Stats.BadLines != 1 {
		t.Fatalf("统计: %+v", p.Stats)
	}
	c := p.Chats[0]
	if c.Title != "水獭的饮食" || c.CreatedAt == nil || c.CreatedAt.Unix() != 1735689600 {
		t.Fatalf("标题 / 时间: %+v", c)
	}
	// 当前分支：用户 → 新回答 → （工具节点跳过）→ 用户（多模态，图片只留占位）
	if len(c.Messages) != 3 || c.Messages[0].Role != "user" || c.Messages[1].Text != "主要吃鱼和甲壳类。" || !strings.Contains(c.Messages[2].Text, "这张图里是水獭吗") {
		t.Fatalf("线性化: %+v", c.Messages)
	}
	if strings.Contains(allText(p), "旧回答") || strings.Contains(allText(p), "raw tool output") {
		t.Fatal("旁支或工具输出不应导入")
	}
	// current_node 缺失时退回最新叶子；项目对话挂到项目上
	if p.Chats[1].ProjectRef != p.Projects[0].ID || len(p.Chats[1].Messages) != 2 {
		t.Fatalf("项目对话: %+v", p.Chats[1])
	}
	// 自定义指令成为记忆候选
	if m := strings.Join(memTexts(p), "|"); !strings.Contains(m, "后端工程师") || !strings.Contains(m, "回答尽量简洁") {
		t.Fatalf("自定义指令: %v", m)
	}
}

func TestMemImportClaudeExport(t *testing.T) {
	p := mustParse(t, []importBlob{mifix(t, "claude/conversations.json"), mifix(t, "claude/projects.json"), mifix(t, "claude/memories.json"),
		{name: "users.json", data: []byte(`[{"uuid":"x","email_address":"a@b.c"}]`)}}, "", "")
	if strings.Join(p.Formats, ",") != fmtClaude+","+fmtText && strings.Join(p.Formats, ",") != fmtClaude {
		t.Fatalf("格式: %v", p.Formats)
	}
	if p.Stats.Chats != 1 || p.Stats.Projects != 2 || p.Stats.BadLines < 2 {
		t.Fatalf("统计: %+v", p.Stats)
	}
	c := p.Chats[0]
	if len(c.Messages) != 3 || c.Messages[0].Role != "user" || !strings.Contains(c.Messages[0].Text, "notes.txt") || c.Messages[2].Text != "旧格式只有 text 字段" {
		t.Fatalf("消息: %+v", c.Messages)
	}
	// 只有 text 字段的旧消息也能读；thinking 与 tool_result 不导入，tool_use 只留名称
	if !strings.Contains(c.Messages[1].Text, "生命周期描述") || strings.Contains(c.Messages[1].Text, "内部思考") || strings.Contains(c.Messages[1].Text, "原始结果") {
		t.Fatalf("助手消息: %q", c.Messages[1].Text)
	}
	pr := p.Projects[0]
	if pr.Name != "写作助手" || pr.Instructions != "用平实的中文润色，不要加表情。" || len(pr.Files) != 2 || pr.Files[0].Text == "" {
		t.Fatalf("项目: %+v", pr)
	}
	if strings.Contains(pr.Files[1].Name, "..") {
		t.Fatalf("文件名应清洗: %q", pr.Files[1].Name)
	}
	if !p.Projects[1].Starter {
		t.Fatal("示例项目应标记 starter")
	}
	if m := strings.Join(memTexts(p), "|"); !strings.Contains(m, "乌龙茶") || !strings.Contains(m, "多雨") || !strings.Contains(m, "周报每周五交") {
		t.Fatalf("memories.json: %v", m)
	}
	if strings.Contains(strings.Join(memTexts(p), "|"), "a@b.c") {
		t.Fatal("users.json 不应导入")
	}
}

func TestMemImportClaudeCode(t *testing.T) {
	p := mustParse(t, []importBlob{mifix(t, "claude_code/session.jsonl"), mifix(t, "claude_code/otter-app/CLAUDE.md"),
		mifix(t, "claude_code/.claude/CLAUDE.md"), mifix(t, "claude_code/memory/MEMORY.md")}, "", "claude_code")
	if p.Stats.Sessions != 1 || p.Stats.BadLines != 1 || p.Stats.Projects != 1 || p.Stats.Assistants != 1 {
		t.Fatalf("统计: %+v %v", p.Stats, p.Formats)
	}
	c := p.Chats[0]
	if c.Title != "健康检查接口" || c.Cwd != "/home/test/otter-app" || c.Source != "claude_code" {
		t.Fatalf("会话: %+v", c)
	}
	txt := allText(p)
	for _, bad := range []string{"RAW-TOOL-OUTPUT", "内部提醒", "子代理", "/init", "想一想"} {
		if strings.Contains(txt, bad) {
			t.Fatalf("不应包含 %q:\n%s", bad, txt)
		}
	}
	// 用户 → 助手（多行合并，工具只留摘要）→ 用户
	if len(c.Messages) != 3 || !strings.Contains(c.Messages[1].Text, "[工具：Bash]") || !strings.Contains(c.Messages[1].Text, "已添加 /healthz") {
		t.Fatalf("消息: %+v", c.Messages)
	}
	pr := p.Projects[0]
	if pr.Kind != "code" || pr.Name != "otter-app" || !strings.Contains(pr.Instructions, "Go 1.22") || c.ProjectRef != pr.ID {
		t.Fatalf("Code 项目: %+v", pr)
	}
	if !strings.Contains(p.Assistants[0].Instructions, "回答用中文") {
		t.Fatalf("全局 CLAUDE.md: %+v", p.Assistants)
	}
	m := strings.Join(memTexts(p), "|")
	if !strings.Contains(m, "偏好 tab 缩进") || !strings.Contains(m, "项目约定 — 提交前跑 lint") || strings.Contains(m, "name: prefs") {
		t.Fatalf("MEMORY.md: %v", m)
	}
}

func TestMemImportCodex(t *testing.T) {
	p := mustParse(t, []importBlob{mifix(t, "codex/rollout-2025-06-01T09-00-00-test.jsonl"), mifix(t, "codex/rollout-zst-test.jsonl.zst"),
		mifix(t, "codex/.codex/AGENTS.md")}, "", "")
	if strings.Join(p.Formats, ",") != fmtCodex+","+fmtMarkdown {
		t.Fatalf("格式: %v", p.Formats)
	}
	// 同一会话（zst 与明文）去重为一个
	if p.Stats.Sessions != 1 || p.Stats.BadLines != 2 {
		t.Fatalf("统计: %+v", p.Stats)
	}
	c := p.Chats[0]
	txt := allText(p)
	for _, bad := range []string{"RAW-CODEX-OUTPUT", "environment_context", "开发者消息", "AGENTS.md instructions"} {
		if strings.Contains(txt, bad) {
			t.Fatalf("不应包含 %q:\n%s", bad, txt)
		}
	}
	if len(c.Messages) != 2 || c.Messages[0].Text != "给 CLI 加一个 --version 参数" || !strings.Contains(c.Messages[1].Text, "[工具：shell]") {
		t.Fatalf("消息: %+v", c.Messages)
	}
	pr := p.Projects[0]
	if pr.Name != "beaver-cli" || pr.Instructions != "用 pnpm，不要用 npm。" || pr.Source != "codex" {
		t.Fatalf("Codex 项目: %+v", pr)
	}
	if len(p.Assistants) != 1 || !strings.Contains(p.Assistants[0].Instructions, "总是先写测试") {
		t.Fatalf("全局 AGENTS.md: %+v", p.Assistants)
	}
}

func TestMemImportPastedText(t *testing.T) {
	b := mifix(t, "pasted.txt")
	p := mustParse(t, nil, string(b.data)+"\n我喜欢简洁的回答。\n", "gemini")
	got := memTexts(p)
	if len(got) != 4 || got[0] != "我喜欢简洁的回答" || p.Memories[0].Source != "gemini" {
		t.Fatalf("粘贴文本（去编号、去标题、批内去重）: %v", got)
	}
	if p.Memories[0].Category != "preference" || p.Memories[1].Category != "dev" {
		t.Fatalf("分类: %+v", p.Memories)
	}
	// 粘贴 JSON 时按 JSON 识别
	p = mustParse(t, nil, `["记住我喜欢绿色"]`, "chatgpt")
	if len(p.Memories) != 1 || p.Memories[0].Source != "chatgpt" {
		t.Fatalf("粘贴 JSON: %+v", p.Memories)
	}
}

func TestMemImportSimilarity(t *testing.T) {
	if !memorySimilar("我喜欢简洁的回答。", "我喜欢简洁的回答") || !memorySimilar("I prefer short answers", "i prefer  short answers!") {
		t.Fatal("应判为重复")
	}
	if memorySimilar("我喜欢喝茶", "我喜欢喝咖啡和吃蛋糕") {
		t.Fatal("不应判为重复")
	}
}

func miZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestMemImportZip(t *testing.T) {
	conv := string(mifix(t, "chatgpt/conversations.json").data)
	z := miZip(t, map[string]string{"export/conversations.json": conv, "export/chat.html": "<html></html>", "export/user.json": `{"email":"x"}`,
		"export/image.png": "\x89PNG", "__MACOSX/._x": "junk"})
	p := mustParse(t, []importBlob{{name: "chatgpt-export.zip", data: z}}, "", "")
	if p.Stats.Chats != 2 || p.Stats.SkipFiles < 3 {
		t.Fatalf("zip: %+v %+v", p.Stats, p.Skipped)
	}
	// 路径穿越、绝对路径 → 整体拒绝
	for _, bad := range []string{"../evil.json", "/abs.json", "C:/x.json", `a\..\b.json`} {
		z := miZip(t, map[string]string{bad: "[]"})
		if _, aerr := parseImport([]importBlob{{name: "x.zip", data: z}}, "", ""); aerr == nil || aerr.status != 400 {
			t.Fatalf("%s 应被拒绝: %v", bad, aerr)
		}
	}
	// 超限：条目数、解压总大小、压缩比（压缩炸弹）
	old := importLimits
	defer func() { importLimits = old }()
	importLimits.ZipEntries = 2
	z = miZip(t, map[string]string{"a.json": "[]", "b.json": "[]", "c.json": "[]"})
	if _, aerr := parseImport([]importBlob{{name: "x.zip", data: z}}, "", ""); aerr == nil || aerr.status != 413 {
		t.Fatalf("条目超限应 413: %v", aerr)
	}
	importLimits = old
	importLimits.ZipTotal = 1000
	z = miZip(t, map[string]string{"a.md": strings.Repeat("x", 2000)})
	if _, aerr := parseImport([]importBlob{{name: "x.zip", data: z}}, "", ""); aerr == nil || aerr.status != 413 {
		t.Fatalf("解压总量超限应 413: %v", aerr)
	}
	importLimits = old
	bomb := miZip(t, map[string]string{"a.md": strings.Repeat("0", 11<<20)}) // 11MB 的 0 压到几 KB
	if _, aerr := parseImport([]importBlob{{name: "x.zip", data: bomb}}, "", ""); aerr == nil || !strings.Contains(aerr.msg, "压缩比") {
		t.Fatalf("压缩炸弹应拒绝: %v", aerr)
	}
}

func TestMemImportTruncation(t *testing.T) {
	old := importLimits
	defer func() { importLimits = old }()
	importLimits.MessageLen = 50
	importLimits.ChatMessages = 3
	var sb strings.Builder
	for i := 0; i < 6; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		sb.WriteString(`{"type":"` + role + `","sessionId":"s","cwd":"/w/p","timestamp":"2025-01-01T00:00:0` + string(rune('0'+i)) + `Z","message":{"role":"` + role + `","content":"` + strings.Repeat("长", 80) + `"}}` + "\n")
	}
	p := mustParse(t, []importBlob{{name: "s.jsonl", data: []byte(sb.String())}}, "", "")
	c := p.Chats[0]
	if len(c.Messages) != 3 || !c.Truncated || !strings.HasSuffix(c.Messages[0].Text, "（已截断）") {
		t.Fatalf("截断: %d %v %q", len(c.Messages), c.Truncated, c.Messages[0].Text)
	}
	// 不认识的 jsonl / 二进制文件：跳过并提示，不报错
	p = mustParse(t, []importBlob{{name: "x.jsonl", data: []byte(`{"foo":1}`)}, {name: "y.txt", data: []byte{0xff, 0xfe, 0x00}}}, "", "")
	if p.Stats.SkipFiles != 2 {
		t.Fatalf("跳过: %+v", p.Skipped)
	}
}
