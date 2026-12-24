package httpapi

import (
	"bytes"
	"testing"
)

func TestUniversalImporterAllSources(t *testing.T) {
	// 1. Claude Code JSONL + CLAUDE.md
	ccRes := parseImportBundle([]importFileInput{
		{Path: "my-app/CLAUDE.md", Content: "# Project Rules\nUse strict TypeScript."},
		{Path: "my-app/session-1.jsonl", Content: `{"type":"summary","summary":"重构登录模块"}
{"type":"user","cwd":"/work/my-app","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"帮我检查 auth.ts"}}
{"type":"assistant","timestamp":"2026-11-01T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"thinking","thinking":"Inspecting auth flow"},{"type":"text","text":"已完成 auth.ts 审查。"}]}}`},
	}, "")
	if ccRes.DetectedSource != "claude_code" || len(ccRes.Conversations) != 1 || len(ccRes.Projects) != 1 {
		t.Fatalf("claude_code parse mismatch: %+v", ccRes)
	}
	if ccRes.Conversations[0].Title != "重构登录模块" || len(ccRes.Conversations[0].Messages) != 2 || ccRes.Conversations[0].Messages[1].Reasoning == "" {
		t.Fatalf("claude_code messages mismatch: %+v", ccRes.Conversations[0])
	}

	// 2. Antigravity / Antigravity CLI transcript.jsonl
	agRes := parseImportBundle([]importFileInput{
		{Path: "brain/conv-1/.system_generated/logs/transcript.jsonl", Content: `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-04T14:26:27Z","content":"<USER_REQUEST>\n优化动画与交互\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"}
{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-04T14:26:30Z","model":"gemini-4-neon","thinking":"Plan animation tokens","response":"已完成三端动效优化。"}`},
	}, "")
	if agRes.DetectedSource != "antigravity" || len(agRes.Conversations) != 1 || agRes.Conversations[0].Messages[0].Text != "优化动画与交互" {
		t.Fatalf("antigravity parse mismatch: %+v", agRes)
	}

	// 3. Claude Desktop / Web export (conversations.json + projects.json)
	cdRes := parseImportBundle([]importFileInput{
		{Path: "projects.json", Content: `[{"uuid":"p1","name":"研究课题","description":"论文整理","prompt_template":"保持学术严谨","docs":[{"filename":"notes.md","content":"# 笔记"}]}]`},
		{Path: "conversations.json", Content: `[{"uuid":"c1","name":"综述大纲","created_at":"2026-11-10T08:00:00Z","chat_messages":[{"sender":"human","text":"写个大纲","created_at":"2026-11-10T08:00:00Z"},{"sender":"assistant","text":"好的，这是大纲。","created_at":"2026-11-10T08:00:05Z"}]}]`},
	}, "")
	if cdRes.DetectedSource != "claude_desktop" || len(cdRes.Conversations) != 1 || len(cdRes.Projects) != 1 || len(cdRes.Projects[0].Files) != 1 {
		t.Fatalf("claude_desktop parse mismatch: %+v", cdRes)
	}

	// 4. ChatGPT Desktop / Web export (mapping tree)
	gptRes := parseImportBundle([]importFileInput{
		{Path: "conversations.json", Content: `[{"id":"g1","title":"SQL 优化","create_time":1730000000,"current_node":"n2","mapping":{"root":{"parent":null,"message":null},"n1":{"parent":"root","message":{"author":{"role":"user"},"content":{"parts":["如何优化索引？"]},"create_time":1730000001}},"n2":{"parent":"n1","message":{"author":{"role":"assistant"},"content":{"parts":["使用复合索引并检查执行计划。"]},"metadata":{"model_slug":"gpt-5"},"create_time":1730000005}}}}]`},
	}, "")
	if gptRes.DetectedSource != "chatgpt" || len(gptRes.Conversations) != 1 || len(gptRes.Conversations[0].Messages) != 2 || gptRes.Conversations[0].Model != "gpt-5" {
		t.Fatalf("chatgpt parse mismatch: %+v", gptRes)
	}

	// 5. Codex CLI rollout-*.jsonl + AGENTS.md
	cxRes := parseImportBundle([]importFileInput{
		{Path: "demo/AGENTS.md", Content: "Follow Go idioms."},
		{Path: "demo/rollout-2026-12-01.jsonl", Content: `{"type":"session_meta","timestamp":"2026-12-01T12:00:00Z","payload":{"cwd":"/repo/demo","model":"o4-mini"}}
{"type":"response_item","timestamp":"2026-12-01T12:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"修复测试"}]}}
{"type":"response_item","timestamp":"2026-12-01T12:00:04Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"测试已全部通过。"}]}}`},
	}, "")
	if cxRes.DetectedSource != "codex_cli" || len(cxRes.Conversations) != 1 || len(cxRes.Projects) != 1 {
		t.Fatalf("codex_cli parse mismatch: %+v", cxRes)
	}

	// 6. Grok Build / Grok export
	gkRes := parseImportBundle([]importFileInput{
		{Path: "prod-grok-backend.json", Content: `{"conversations":[{"conversation":{"id":"k1","title":"Rust 并发","create_time":"2026-11-20T09:00:00Z"},"responses":[{"response":{"sender":"human","message":"解释 Send 和 Sync","create_time":"2026-11-20T09:00:00Z"}},{"response":{"sender":"assistant","message":"Send 允许跨线程转移所有权。","thinking_trace":"Recall Rust traits","model":"grok-4","create_time":"2026-11-20T09:00:03Z"}}]}]}`},
	}, "")
	if gkRes.DetectedSource != "grok_build" || len(gkRes.Conversations) != 1 || gkRes.Conversations[0].Messages[1].Reasoning == "" {
		t.Fatalf("grok_build parse mismatch: %+v", gkRes)
	}

	// 7. Generic Markdown transcript
	mdRes := parseImportBundle([]importFileInput{
		{Path: "notes.md", Content: "# 旅行攻略\n\n## User\n推荐京都三日游\n\n## Assistant\n第一天去清水寺与伏见稻荷。"},
	}, "")
	if mdRes.DetectedSource != "markdown" || len(mdRes.Conversations) != 1 || mdRes.Conversations[0].Title != "旅行攻略" {
		t.Fatalf("markdown parse mismatch: %+v", mdRes)
	}
}

func TestImportPreviewAndCommitAPI(t *testing.T) {
	e, _, tok := m5Setup(t)
	payload := map[string]any{
		"files": []map[string]string{
			{"path": "demo/CLAUDE.md", "content": "遵守代码规范"},
			{"path": "demo/s1.jsonl", "content": `{"type":"user","cwd":"/work/demo","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"你好 Claude Code"}}
{"type":"assistant","timestamp":"2026-12-01T10:00:02Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"thinking","thinking":"Greeting user"},{"type":"text","text":"你好，随时可以开始！"}]}}`},
		},
	}
	code, b := e.call("POST", api5+"/import/preview", tok, payload)
	if code != 200 || !bytes.Contains(b, []byte(`"detectedSource":"claude_code"`)) {
		t.Fatalf("import preview: %d %s", code, b)
	}
	code, b = e.call("POST", api5+"/import/commit", tok, payload)
	if code != 201 {
		t.Fatalf("import commit: %d %s", code, b)
	}
	res := jsonOf[struct {
		ProjectsCreated int    `json:"projectsCreated"`
		ChatsCreated    int    `json:"chatsCreated"`
		MessagesCreated int    `json:"messagesCreated"`
		FirstChatID     string `json:"firstChatId"`
		FirstProjectID  string `json:"firstProjectId"`
	}](b)
	if res.ProjectsCreated != 1 || res.ChatsCreated != 1 || res.MessagesCreated != 2 || res.FirstChatID == "" || res.FirstProjectID == "" {
		t.Fatalf("unexpected commit result: %+v", res)
	}
	// 验证导入后的对话可通过 GET /chats/{id} 完整读出
	if c, cb := e.call("GET", api5+"/chats/"+res.FirstChatID, tok, nil); c != 200 || !bytes.Contains(cb, []byte("Greeting user")) {
		t.Fatalf("imported chat readback: %d %s", c, cb)
	}
}
