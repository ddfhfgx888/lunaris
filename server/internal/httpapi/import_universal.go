package httpapi

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// 通用对话与项目导入引擎：支持 Claude Code、Antigravity / Antigravity CLI、Claude Desktop / Web、
// ChatGPT Desktop / Web、Codex CLI、Grok Build / Grok 导出以及通用 Markdown / JSON。

const (
	maxImportBodyBytes  = 32 << 20 // 单次导入请求上限 32MB
	maxImportZipUnzip   = 48 << 20 // ZIP 解压后总字节上限 48MB
	maxImportFiles      = 400
	maxImportConvs      = 200
	maxImportMsgsPerCnv = 500
	maxImportMsgRunes   = 40000
)

var importSourceLabels = map[string]string{
	"claude_code":    "Claude Code",
	"antigravity":    "Antigravity / CLI",
	"claude_desktop": "Claude Desktop / Web",
	"chatgpt":        "ChatGPT Desktop / Web",
	"codex_cli":      "Codex CLI",
	"grok_build":     "Grok Build / Grok",
	"markdown":       "Markdown / JSON",
}

type importFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type importedMessage struct {
	Role      string    `json:"role"` // user | assistant
	Text      string    `json:"text"`
	Reasoning string    `json:"reasoning,omitempty"`
	Model     string    `json:"model,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type importedConv struct {
	Key        string            `json:"key"`
	Title      string            `json:"title"`
	Source     string            `json:"source"`
	Model      string            `json:"model,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	ProjectKey string            `json:"projectKey,omitempty"`
	Messages   []importedMessage `json:"messages"`
}

type importedProjectFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type importedProject struct {
	Key          string                `json:"key"`
	Name         string                `json:"name"`
	Instructions string                `json:"instructions,omitempty"`
	Goal         string                `json:"goal,omitempty"`
	Files        []importedProjectFile `json:"files,omitempty"`
}

type importParseResult struct {
	DetectedSource string
	Warnings       []string
	Projects       []importedProject
	Conversations  []importedConv
}

func stableKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func clipRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

func inferTitle(fallback string, msgs []importedMessage) string {
	if t := strings.TrimSpace(fallback); t != "" {
		return clipRunes(strings.ReplaceAll(t, "\n", " "), 60)
	}
	for _, m := range msgs {
		if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
			line := strings.SplitN(strings.TrimSpace(m.Text), "\n", 2)[0]
			return clipRunes(line, 48)
		}
	}
	return "导入的对话"
}

func parseFlexibleTime(v any) time.Time {
	switch x := v.(type) {
	case float64:
		if x > 1e12 {
			return time.UnixMilli(int64(x)).UTC()
		}
		if x > 1e8 {
			return time.Unix(int64(x), 0).UTC()
		}
	case int64:
		if x > 1e12 {
			return time.UnixMilli(x).UTC()
		}
		if x > 1e8 {
			return time.Unix(x, 0).UTC()
		}
	case string:
		s := strings.TrimSpace(x)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC()
			}
		}
	case map[string]any:
		if d, ok := x["$date"]; ok {
			return parseFlexibleTime(d)
		}
		if n, ok := x["$numberLong"]; ok {
			if s, ok := n.(string); ok {
				var ms int64
				for _, ch := range s {
					if ch >= '0' && ch <= '9' {
						ms = ms*10 + int64(ch-'0')
					}
				}
				if ms > 0 {
					return parseFlexibleTime(ms)
				}
			}
		}
	}
	return time.Now().UTC()
}

// expandUploadFiles 把上传的原始文件（含 .zip 压缩包）安全展开为扁平文本文件列表。
func expandUploadFiles(rawFiles []struct {
	Name string
	Data []byte
}) ([]importFileInput, []string) {
	var out []importFileInput
	var warns []string
	var totalBytes int64
	for _, rf := range rawFiles {
		name := strings.ReplaceAll(strings.TrimSpace(rf.Name), "\\", "/")
		if name == "" {
			name = "upload.json"
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".zip") || (len(rf.Data) >= 4 && bytes.Equal(rf.Data[:2], []byte("PK"))) {
			zr, err := zip.NewReader(bytes.NewReader(rf.Data), int64(len(rf.Data)))
			if err != nil {
				warns = append(warns, "无法解压 "+path.Base(name)+"："+err.Error())
				continue
			}
			for _, f := range zr.File {
				if f.FileInfo().IsDir() || len(out) >= maxImportFiles {
					continue
				}
				clean := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
				if strings.HasPrefix(clean, "__MACOSX") || path.Base(clean) == ".DS_Store" || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
					continue
				}
				ext := strings.ToLower(path.Ext(clean))
				if ext != ".json" && ext != ".jsonl" && ext != ".md" && ext != ".txt" && ext != ".markdown" {
					continue
				}
				rc, err := f.Open()
				if err != nil {
					continue
				}
				b, err := io.ReadAll(io.LimitReader(rc, 12<<20))
				rc.Close()
				if err != nil || !utf8.Valid(b) {
					continue
				}
				totalBytes += int64(len(b))
				if totalBytes > maxImportZipUnzip {
					warns = append(warns, "压缩包体积过大，仅解析前 48MB 文本内容")
					break
				}
				out = append(out, importFileInput{Path: clean, Content: string(b)})
			}
			continue
		}
		if len(out) >= maxImportFiles {
			break
		}
		if utf8.Valid(rf.Data) {
			out = append(out, importFileInput{Path: name, Content: string(rf.Data)})
		} else {
			warns = append(warns, "跳过非文本文件："+path.Base(name))
		}
	}
	return out, warns
}

// ---------- 各平台格式解析器 ----------

var (
	reUserRequest  = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	reAddMeta      = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*?</ADDITIONAL_METADATA>`)
	reSettingsChg  = regexp.MustCompile(`(?s)<USER_SETTINGS_CHANGE>.*?</USER_SETTINGS_CHANGE>`)
	reContextSum   = regexp.MustCompile(`(?s)<CONTEXT_SUMMARY>.*?</CONTEXT_SUMMARY>`)
	reSystemTags   = regexp.MustCompile(`(?s)<(system-reminder|command-name|local-command-stdout|local-command-caveat)>.*?</(system-reminder|command-name|local-command-stdout|local-command-caveat)>`)
)

func cleanUserText(s string) string {
	if m := reUserRequest.FindStringSubmatch(s); len(m) == 2 {
		s = m[1]
	}
	s = reAddMeta.ReplaceAllString(s, "")
	s = reSettingsChg.ReplaceAllString(s, "")
	s = reContextSum.ReplaceAllString(s, "")
	s = reSystemTags.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func extractBlocks(raw any) (text string, reasoning string) {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v), ""
	case []any:
		var ts, rs []string
		for _, item := range v {
			switch it := item.(type) {
			case string:
				if s := strings.TrimSpace(it); s != "" {
					ts = append(ts, s)
				}
			case map[string]any:
				typ, _ := it["type"].(string)
				switch typ {
				case "thinking", "reasoning":
					if th, _ := it["thinking"].(string); strings.TrimSpace(th) != "" {
						rs = append(rs, strings.TrimSpace(th))
					} else if tx, _ := it["text"].(string); strings.TrimSpace(tx) != "" {
						rs = append(rs, strings.TrimSpace(tx))
					}
				case "text", "input_text", "output_text", "":
					if tx, _ := it["text"].(string); strings.TrimSpace(tx) != "" {
						ts = append(ts, strings.TrimSpace(tx))
					} else if c, _ := it["content"].(string); strings.TrimSpace(c) != "" {
						ts = append(ts, strings.TrimSpace(c))
					}
				}
			}
		}
		return strings.Join(ts, "\n\n"), strings.Join(rs, "\n\n")
	}
	return "", ""
}

// parseJSONLFile 自动识别 Claude Code、Antigravity / CLI、Codex CLI、Grok Build 的 JSONL 对话记录。
func parseJSONLFile(filePath, content, hint string) (source string, convs []importedConv, projectName string) {
	sc := bufio.NewScanner(strings.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 8<<20)

	var (
		msgs       []importedMessage
		title      string
		model      string
		cwd        string
		detected   = hint
		firstTime  time.Time
		agHistory  bool
		codexHist  = map[string][]importedMessage{}
		codexOrder []string
	)

	appendMsg := func(role, text, reasoning, m string, ts time.Time) {
		text = strings.TrimSpace(text)
		reasoning = strings.TrimSpace(reasoning)
		if role == "user" {
			text = cleanUserText(text)
		}
		if text == "" && reasoning == "" {
			return
		}
		if firstTime.IsZero() && !ts.IsZero() {
			firstTime = ts
		}
		if m != "" && model == "" {
			model = m
		}
		// 合并连续同角色回复（如 Antigravity 多步思考或 Claude Code 流式分片）
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == role && role == "assistant" {
			last := &msgs[len(msgs)-1]
			if reasoning != "" {
				if last.Reasoning != "" {
					last.Reasoning += "\n\n" + reasoning
				} else {
					last.Reasoning = reasoning
				}
			}
			if text != "" {
				if last.Text != "" {
					last.Text += "\n\n" + text
				} else {
					last.Text = text
				}
			}
			return
		}
		if len(msgs) < maxImportMsgsPerCnv {
			msgs = append(msgs, importedMessage{
				Role:      role,
				Text:      clipRunes(text, maxImportMsgRunes),
				Reasoning: clipRunes(reasoning, maxImportMsgRunes),
				Model:     m,
				CreatedAt: ts,
			})
		}
	}

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		typ, _ := obj["type"].(string)

		// 1) Antigravity / Antigravity CLI transcript.jsonl
		if typ == "USER_INPUT" || typ == "PLANNER_RESPONSE" || typ == "MODEL_RESPONSE" {
			detected = "antigravity"
			agHistory = true
			ts := parseFlexibleTime(obj["created_at"])
			if typ == "USER_INPUT" {
				if c, _ := obj["content"].(string); c != "" {
					appendMsg("user", c, "", "", ts)
				}
			} else {
				th, _ := obj["thinking"].(string)
				m, _ := obj["model"].(string)
				txt, _ := obj["response"].(string)
				if txt == "" {
					txt, _ = obj["content"].(string)
				}
				// 检查 notify_user 工具调用里的面向用户回复
				if txt == "" {
					if tcs, ok := obj["tool_calls"].([]any); ok {
						for _, tc := range tcs {
							if mTC, ok := tc.(map[string]any); ok {
								if n, _ := mTC["name"].(string); n == "notify_user" {
									if args, ok := mTC["args"].(map[string]any); ok {
										if msg, _ := args["Message"].(string); msg != "" {
											txt = strings.Trim(msg, "\"")
										}
									}
								}
							}
						}
					}
				}
				if txt != "" || th != "" {
					appendMsg("assistant", txt, th, m, ts)
				}
			}
			continue
		}

		// 2) Codex CLI rollout-*.jsonl
		if typ == "session_meta" || typ == "response_item" || typ == "event_msg" {
			detected = "codex_cli"
			ts := parseFlexibleTime(obj["timestamp"])
			payload, _ := obj["payload"].(map[string]any)
			if payload == nil {
				continue
			}
			switch typ {
			case "session_meta":
				if c, _ := payload["cwd"].(string); c != "" && cwd == "" {
					cwd = c
				}
				if m, _ := payload["model"].(string); m != "" && model == "" {
					model = m
				}
			case "response_item":
				if pt, _ := payload["type"].(string); pt == "message" {
					role, _ := payload["role"].(string)
					if role == "user" || role == "assistant" {
						tx, rs := extractBlocks(payload["content"])
						appendMsg(role, tx, rs, model, ts)
					}
				}
			case "event_msg":
				pt, _ := payload["type"].(string)
				switch pt {
				case "user_message":
					if m, _ := payload["message"].(string); m != "" {
						appendMsg("user", m, "", "", ts)
					}
				case "agent_message":
					if m, _ := payload["message"].(string); m != "" {
						appendMsg("assistant", m, "", model, ts)
					}
				case "agent_reasoning":
					if m, _ := payload["text"].(string); m != "" {
						appendMsg("assistant", "", m, model, ts)
					}
				}
			}
			continue
		}

		// 3) Codex CLI history.jsonl ({ session_id, ts, text })
		if sid, ok := obj["session_id"].(string); ok && sid != "" {
			if tx, ok := obj["text"].(string); ok && strings.TrimSpace(tx) != "" && obj["message"] == nil {
				detected = "codex_cli"
				if _, exists := codexHist[sid]; !exists {
					codexOrder = append(codexOrder, sid)
				}
				codexHist[sid] = append(codexHist[sid], importedMessage{
					Role: "user", Text: clipRunes(tx, maxImportMsgRunes), CreatedAt: parseFlexibleTime(obj["ts"]),
				})
				continue
			}
		}

		// 4) Claude Code (~/.claude/projects/<proj>/*.jsonl)
		if typ == "summary" {
			if s, _ := obj["summary"].(string); strings.TrimSpace(s) != "" {
				title = s
				if detected == "" {
					detected = "claude_code"
				}
			}
			continue
		}
		if (typ == "user" || typ == "assistant") && obj["message"] != nil {
			if detected == "" || detected == "auto" {
				detected = "claude_code"
			}
			if c, _ := obj["cwd"].(string); c != "" && cwd == "" {
				cwd = c
			}
			ts := parseFlexibleTime(obj["timestamp"])
			if msgObj, ok := obj["message"].(map[string]any); ok {
				role, _ := msgObj["role"].(string)
				if role != "user" && role != "assistant" {
					role = typ
				}
				m, _ := msgObj["model"].(string)
				tx, rs := extractBlocks(msgObj["content"])
				appendMsg(role, tx, rs, m, ts)
			}
			continue
		}

		// 5) Grok Build / 通用 JSONL ({ role/sender, content/message, thinking_trace/reasoning })
		role, _ := obj["role"].(string)
		if role == "" {
			role, _ = obj["sender"].(string)
		}
		if role == "human" {
			role = "user"
		}
		if role == "model" || role == "grok" || role == "bot" {
			role = "assistant"
		}
		if role == "user" || role == "assistant" {
			if detected == "" || detected == "auto" {
				if _, hasTrace := obj["thinking_trace"]; hasTrace {
					detected = "grok_build"
				} else {
					detected = "markdown"
				}
			}
			tx, rs := extractBlocks(obj["content"])
			if tx == "" {
				tx, _ = obj["message"].(string)
			}
			if rs == "" {
				rs, _ = obj["thinking_trace"].(string)
			}
			if rs == "" {
				rs, _ = obj["reasoning"].(string)
			}
			m, _ := obj["model"].(string)
			ts := parseFlexibleTime(obj["timestamp"])
			if obj["created_at"] != nil {
				ts = parseFlexibleTime(obj["created_at"])
			} else if obj["create_time"] != nil {
				ts = parseFlexibleTime(obj["create_time"])
			}
			appendMsg(role, tx, rs, m, ts)
		}
	}

	if len(codexOrder) > 0 && len(msgs) == 0 {
		for _, sid := range codexOrder {
			ms := codexHist[sid]
			if len(ms) == 0 {
				continue
			}
			convs = append(convs, importedConv{
				Key:       stableKey("codex_hist", sid),
				Title:     inferTitle("", ms),
				Source:    "codex_cli",
				CreatedAt: ms[0].CreatedAt,
				Messages:  ms,
			})
		}
		return "codex_cli", convs, ""
	}

	if len(msgs) == 0 {
		return detected, nil, ""
	}

	if cwd != "" {
		projectName = filepath.Base(strings.TrimRight(strings.ReplaceAll(cwd, "\\", "/"), "/"))
	} else if agHistory {
		// 从 brain/<conv-id>/.system_generated/logs/transcript.jsonl 中提取会话短 ID
		parts := strings.Split(strings.ReplaceAll(filePath, "\\", "/"), "/")
		for i, p := range parts {
			if p == "brain" && i+1 < len(parts) && title == "" {
				title = inferTitle("", msgs)
			}
		}
	}
	if detected == "" || detected == "auto" {
		detected = "markdown"
	}
	if firstTime.IsZero() {
		firstTime = time.Now().UTC()
	}
	convs = append(convs, importedConv{
		Key:       stableKey(detected, filePath, inferTitle(title, msgs)),
		Title:     inferTitle(title, msgs),
		Source:    detected,
		Model:     model,
		CreatedAt: firstTime,
		Messages:  msgs,
	})
	return detected, convs, projectName
}

// parseChatGPTConversations 解析 ChatGPT Web / Desktop 导出的 conversations.json（带 mapping 树结构）。
func parseChatGPTConversations(arr []any) []importedConv {
	var out []importedConv
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		mapping, ok := m["mapping"].(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		title, _ := m["title"].(string)
		created := parseFlexibleTime(m["create_time"])
		cur, _ := m["current_node"].(string)

		// 沿 current_node 向上回溯主分支；若无 current_node 则找最深节点
		var chain []map[string]any
		visited := map[string]bool{}
		for cur != "" && !visited[cur] {
			visited[cur] = true
			node, ok := mapping[cur].(map[string]any)
			if !ok {
				break
			}
			chain = append(chain, node)
			cur, _ = node["parent"].(string)
		}
		// 反转为正序
		for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
			chain[i], chain[j] = chain[j], chain[i]
		}
		if len(chain) == 0 {
			for _, v := range mapping {
				if node, ok := v.(map[string]any); ok {
					chain = append(chain, node)
				}
			}
		}

		var msgs []importedMessage
		var model string
		for _, node := range chain {
			msg, ok := node["message"].(map[string]any)
			if !ok || msg == nil {
				continue
			}
			author, _ := msg["author"].(map[string]any)
			role, _ := author["role"].(string)
			if role != "user" && role != "assistant" {
				continue
			}
			content, _ := msg["content"].(map[string]any)
			if content == nil {
				continue
			}
			var text, reasoning string
			if parts, ok := content["parts"].([]any); ok {
				text, _ = extractBlocks(parts)
			} else if tx, _ := content["text"].(string); tx != "" {
				text = strings.TrimSpace(tx)
			}
			if thoughts, ok := content["thoughts"].([]any); ok {
				var rs []string
				for _, th := range thoughts {
					if tm, ok := th.(map[string]any); ok {
						if c, _ := tm["content"].(string); strings.TrimSpace(c) != "" {
							rs = append(rs, strings.TrimSpace(c))
						}
					}
				}
				reasoning = strings.Join(rs, "\n\n")
			}
			if text == "" && reasoning == "" {
				continue
			}
			if meta, ok := msg["metadata"].(map[string]any); ok {
				if slug, _ := meta["model_slug"].(string); slug != "" && model == "" {
					model = slug
				}
			}
			ts := parseFlexibleTime(msg["create_time"])
			if len(msgs) < maxImportMsgsPerCnv {
				msgs = append(msgs, importedMessage{
					Role: role, Text: clipRunes(text, maxImportMsgRunes), Reasoning: clipRunes(reasoning, maxImportMsgRunes), Model: model, CreatedAt: ts,
				})
			}
		}
		if len(msgs) == 0 {
			continue
		}
		out = append(out, importedConv{
			Key: stableKey("chatgpt", id, title), Title: inferTitle(title, msgs), Source: "chatgpt", Model: model, CreatedAt: created, Messages: msgs,
		})
	}
	return out
}

// parseClaudeExport 解析 Claude Desktop / Claude Web 导出的 conversations.json 与 projects.json。
func parseClaudeConversations(arr []any) []importedConv {
	var out []importedConv
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		cms, ok := m["chat_messages"].([]any)
		if !ok {
			continue
		}
		id, _ := m["uuid"].(string)
		title, _ := m["name"].(string)
		created := parseFlexibleTime(m["created_at"])
		var msgs []importedMessage
		for _, item := range cms {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			sender, _ := cm["sender"].(string)
			role := "assistant"
			if sender == "human" || sender == "user" {
				role = "user"
			}
			tx, rs := extractBlocks(cm["content"])
			if tx == "" {
				tx, _ = cm["text"].(string)
				tx = strings.TrimSpace(tx)
			}
			if tx == "" && rs == "" {
				continue
			}
			if len(msgs) < maxImportMsgsPerCnv {
				msgs = append(msgs, importedMessage{
					Role: role, Text: clipRunes(tx, maxImportMsgRunes), Reasoning: clipRunes(rs, maxImportMsgRunes), CreatedAt: parseFlexibleTime(cm["created_at"]),
				})
			}
		}
		if len(msgs) == 0 {
			continue
		}
		out = append(out, importedConv{
			Key: stableKey("claude_desktop", id, title), Title: inferTitle(title, msgs), Source: "claude_desktop", CreatedAt: created, Messages: msgs,
		})
	}
	return out
}

func parseClaudeProjects(arr []any) []importedProject {
	var out []importedProject
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if strings.TrimSpace(name) == "" {
			continue
		}
		id, _ := m["uuid"].(string)
		desc, _ := m["description"].(string)
		ins, _ := m["prompt_template"].(string)
		var files []importedProjectFile
		if docs, ok := m["docs"].([]any); ok {
			for _, d := range docs {
				dm, ok := d.(map[string]any)
				if !ok {
					continue
				}
				fn, _ := dm["filename"].(string)
				fc, _ := dm["content"].(string)
				if fn != "" && fc != "" {
					files = append(files, importedProjectFile{Name: fn, Content: clipRunes(fc, 60000)})
				}
			}
		}
		out = append(out, importedProject{
			Key:          stableKey("claude_proj", id, name),
			Name:         clipRunes(name, 80),
			Goal:         clipRunes(desc, 300),
			Instructions: clipRunes(ins, 12000),
			Files:        files,
		})
	}
	return out
}

// parseGrokExport 解析 Grok / Grok Build 导出的 prod-grok-backend.json 或对话列表。
func parseGrokConversations(convsRaw []any) []importedConv {
	var out []importedConv
	for _, raw := range convsRaw {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		convMeta, _ := entry["conversation"].(map[string]any)
		resps, _ := entry["responses"].([]any)
		if len(resps) == 0 {
			continue
		}
		id, _ := convMeta["id"].(string)
		title, _ := convMeta["title"].(string)
		created := parseFlexibleTime(convMeta["create_time"])
		var msgs []importedMessage
		var model string
		for _, r := range resps {
			rm, ok := r.(map[string]any)
			if !ok {
				continue
			}
			if inner, ok := rm["response"].(map[string]any); ok {
				rm = inner
			}
			sender, _ := rm["sender"].(string)
			role := "assistant"
			if strings.EqualFold(sender, "human") || strings.EqualFold(sender, "user") {
				role = "user"
			}
			tx, _ := rm["message"].(string)
			th, _ := rm["thinking_trace"].(string)
			m, _ := rm["model"].(string)
			if m != "" && model == "" {
				model = m
			}
			if strings.TrimSpace(tx) == "" && strings.TrimSpace(th) == "" {
				continue
			}
			if len(msgs) < maxImportMsgsPerCnv {
				msgs = append(msgs, importedMessage{
					Role: role, Text: clipRunes(tx, maxImportMsgRunes), Reasoning: clipRunes(th, maxImportMsgRunes), Model: m, CreatedAt: parseFlexibleTime(rm["create_time"]),
				})
			}
		}
		if len(msgs) == 0 {
			continue
		}
		out = append(out, importedConv{
			Key: stableKey("grok_build", id, title), Title: inferTitle(title, msgs), Source: "grok_build", Model: model, CreatedAt: created, Messages: msgs,
		})
	}
	return out
}

// parseMarkdownTranscript 解析通用 Markdown 对话文档（## User / ## Assistant / **用户** 等分段）。
func parseMarkdownTranscript(filePath, content string) *importedConv {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var msgs []importedMessage
	var curRole string
	var buf []string
	var title string
	flush := func() {
		if curRole != "" {
			tx := strings.TrimSpace(strings.Join(buf, "\n"))
			if tx != "" && len(msgs) < maxImportMsgsPerCnv {
				msgs = append(msgs, importedMessage{Role: curRole, Text: clipRunes(tx, maxImportMsgRunes), CreatedAt: time.Now().UTC()})
			}
		}
		buf = nil
	}
	for _, ln := range lines {
		tr := strings.TrimSpace(ln)
		if title == "" && strings.HasPrefix(tr, "# ") {
			title = strings.TrimSpace(strings.TrimPrefix(tr, "# "))
			continue
		}
		low := strings.ToLower(strings.Trim(tr, "#*：: "))
		if (strings.HasPrefix(tr, "##") || strings.HasPrefix(tr, "**")) && (low == "user" || low == "human" || low == "用户" || low == "我" || low == "prompt") {
			flush()
			curRole = "user"
			continue
		}
		if (strings.HasPrefix(tr, "##") || strings.HasPrefix(tr, "**")) && (low == "assistant" || low == "claude" || low == "chatgpt" || low == "grok" || low == "ai" || low == "助手" || low == "model") {
			flush()
			curRole = "assistant"
			continue
		}
		buf = append(buf, ln)
	}
	flush()
	if len(msgs) < 2 {
		return nil
	}
	if title == "" {
		title = strings.TrimSuffix(path.Base(filePath), path.Ext(filePath))
	}
	return &importedConv{
		Key: stableKey("markdown", filePath, title), Title: inferTitle(title, msgs), Source: "markdown", CreatedAt: time.Now().UTC(), Messages: msgs,
	}
}

// parseImportBundle 统一解析来自任意来源的文件列表。
func parseImportBundle(files []importFileInput, sourceHint string) importParseResult {
	res := importParseResult{DetectedSource: sourceHint}
	projByKey := map[string]*importedProject{}
	projOrder := []string{}
	ensureProject := func(name string) *importedProject {
		n := strings.TrimSpace(name)
		if n == "" {
			n = "导入的项目"
		}
		k := stableKey("proj", strings.ToLower(n))
		if p, ok := projByKey[k]; ok {
			return p
		}
		p := &importedProject{Key: k, Name: clipRunes(n, 80)}
		projByKey[k] = p
		projOrder = append(projOrder, k)
		return p
	}

	sourceHits := map[string]int{}
	addSource := func(s string) {
		if s != "" && s != "auto" {
			sourceHits[s]++
		}
	}

	for _, f := range files {
		p := strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/")
		base := path.Base(p)
		lowerBase := strings.ToLower(base)
		ext := strings.ToLower(path.Ext(base))

		// 1) 项目指令文件（CLAUDE.md / AGENTS.md / GROK.md / GEMINI.md）
		if lowerBase == "claude.md" || lowerBase == "agents.md" || lowerBase == "grok.md" || lowerBase == "gemini.md" {
			dirName := path.Base(path.Dir(p))
			if dirName == "." || dirName == "/" {
				dirName = strings.TrimSuffix(base, path.Ext(base)) + " 项目"
			}
			proj := ensureProject(dirName)
			if proj.Instructions == "" {
				proj.Instructions = clipRunes(f.Content, 12000)
			} else {
				proj.Instructions = clipRunes(proj.Instructions+"\n\n"+f.Content, 12000)
			}
			proj.Files = append(proj.Files, importedProjectFile{Name: base, Content: clipRunes(f.Content, 60000)})
			switch lowerBase {
			case "claude.md":
				addSource("claude_code")
			case "agents.md":
				addSource("codex_cli")
			case "grok.md":
				addSource("grok_build")
			case "gemini.md":
				addSource("antigravity")
			}
			continue
		}

		// 2) JSONL 会话文件（Claude Code / Antigravity / Codex CLI / Grok Build）
		if ext == ".jsonl" {
			src, convs, projName := parseJSONLFile(p, f.Content, sourceHint)
			addSource(src)
			var pk string
			if projName != "" {
				pk = ensureProject(projName).Key
			}
			for i := range convs {
				if pk != "" && convs[i].ProjectKey == "" {
					convs[i].ProjectKey = pk
				}
				if len(res.Conversations) < maxImportConvs {
					res.Conversations = append(res.Conversations, convs[i])
				}
			}
			continue
		}

		// 3) JSON 文件（ChatGPT / Claude Desktop / Grok / 通用对话数组）
		if ext == ".json" {
			var top any
			if err := json.Unmarshal([]byte(f.Content), &top); err != nil {
				res.Warnings = append(res.Warnings, "JSON 解析失败："+base)
				continue
			}
			switch v := top.(type) {
			case []any:
				if len(v) == 0 {
					continue
				}
				first, _ := v[0].(map[string]any)
				if first == nil {
					continue
				}
				switch {
				case first["mapping"] != nil:
					addSource("chatgpt")
					for _, c := range parseChatGPTConversations(v) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				case first["chat_messages"] != nil:
					addSource("claude_desktop")
					for _, c := range parseClaudeConversations(v) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				case first["prompt_template"] != nil || first["docs"] != nil:
					addSource("claude_desktop")
					for _, pr := range parseClaudeProjects(v) {
						if _, ok := projByKey[pr.Key]; !ok {
							cp := pr
							projByKey[pr.Key] = &cp
							projOrder = append(projOrder, pr.Key)
						}
					}
				case first["conversation"] != nil && first["responses"] != nil:
					addSource("grok_build")
					for _, c := range parseGrokConversations(v) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				case first["role"] != nil || first["sender"] != nil:
					// 扁平消息数组 [{ role, content }]
					var msgs []importedMessage
					for _, item := range v {
						im, ok := item.(map[string]any)
						if !ok {
							continue
						}
						role, _ := im["role"].(string)
						if role == "" {
							role, _ = im["sender"].(string)
						}
						if role == "human" {
							role = "user"
						}
						if role != "user" && role != "assistant" {
							continue
						}
						tx, rs := extractBlocks(im["content"])
						if tx == "" {
							tx, _ = im["text"].(string)
						}
						if tx == "" {
							tx, _ = im["message"].(string)
						}
						if strings.TrimSpace(tx) != "" || strings.TrimSpace(rs) != "" {
							msgs = append(msgs, importedMessage{Role: role, Text: clipRunes(tx, maxImportMsgRunes), Reasoning: clipRunes(rs, maxImportMsgRunes), CreatedAt: parseFlexibleTime(im["created_at"])})
						}
					}
					if len(msgs) > 0 {
						addSource("markdown")
						res.Conversations = append(res.Conversations, importedConv{
							Key: stableKey("json_msgs", p), Title: inferTitle(strings.TrimSuffix(base, ext), msgs), Source: "markdown", CreatedAt: msgs[0].CreatedAt, Messages: msgs,
						})
					}
				}
			case map[string]any:
				// Grok prod-grok-backend.json: { conversations: [{ conversation, responses }] }
				if convs, ok := v["conversations"].([]any); ok {
					// 区分 Grok / Claude / ChatGPT 包装对象
					if len(convs) > 0 {
						if fm, ok := convs[0].(map[string]any); ok {
							switch {
							case fm["responses"] != nil:
								addSource("grok_build")
								for _, c := range parseGrokConversations(convs) {
									if len(res.Conversations) < maxImportConvs {
										res.Conversations = append(res.Conversations, c)
									}
								}
							case fm["mapping"] != nil:
								addSource("chatgpt")
								for _, c := range parseChatGPTConversations(convs) {
									if len(res.Conversations) < maxImportConvs {
										res.Conversations = append(res.Conversations, c)
									}
								}
							case fm["chat_messages"] != nil:
								addSource("claude_desktop")
								for _, c := range parseClaudeConversations(convs) {
									if len(res.Conversations) < maxImportConvs {
										res.Conversations = append(res.Conversations, c)
									}
								}
							}
						}
					}
				} else if v["mapping"] != nil {
					addSource("chatgpt")
					for _, c := range parseChatGPTConversations([]any{v}) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				} else if v["chat_messages"] != nil {
					addSource("claude_desktop")
					for _, c := range parseClaudeConversations([]any{v}) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				} else if v["responses"] != nil {
					addSource("grok_build")
					for _, c := range parseGrokConversations([]any{v}) {
						if len(res.Conversations) < maxImportConvs {
							res.Conversations = append(res.Conversations, c)
						}
					}
				} else if ms, ok := v["messages"].([]any); ok {
					var msgs []importedMessage
					for _, item := range ms {
						im, ok := item.(map[string]any)
						if !ok {
							continue
						}
						role, _ := im["role"].(string)
						if role == "human" {
							role = "user"
						}
						if role != "user" && role != "assistant" {
							continue
						}
						tx, rs := extractBlocks(im["content"])
						if tx == "" {
							tx, _ = im["text"].(string)
						}
						if strings.TrimSpace(tx) != "" || strings.TrimSpace(rs) != "" {
							msgs = append(msgs, importedMessage{Role: role, Text: clipRunes(tx, maxImportMsgRunes), Reasoning: clipRunes(rs, maxImportMsgRunes), CreatedAt: parseFlexibleTime(im["createdAt"])})
						}
					}
					if len(msgs) > 0 {
						ttl, _ := v["title"].(string)
						addSource("markdown")
						res.Conversations = append(res.Conversations, importedConv{
							Key: stableKey("json_obj", p, ttl), Title: inferTitle(ttl, msgs), Source: "markdown", CreatedAt: msgs[0].CreatedAt, Messages: msgs,
						})
					}
				}
			}
			continue
		}

		// 4) Markdown / 文本：先尝试按对话记录解析，否则归入所在目录项目的参考文档
		if ext == ".md" || ext == ".markdown" || ext == ".txt" {
			if c := parseMarkdownTranscript(p, f.Content); c != nil {
				addSource("markdown")
				if len(res.Conversations) < maxImportConvs {
					res.Conversations = append(res.Conversations, *c)
				}
			} else if strings.TrimSpace(f.Content) != "" {
				dirName := path.Base(path.Dir(p))
				if dirName == "." || dirName == "/" {
					dirName = "导入的知识库"
				}
				proj := ensureProject(dirName)
				if len(proj.Files) < 30 {
					proj.Files = append(proj.Files, importedProjectFile{Name: base, Content: clipRunes(f.Content, 60000)})
				}
			}
		}
	}

	// 汇总检测来源
	if res.DetectedSource == "" || res.DetectedSource == "auto" {
		best, bestN := "markdown", 0
		for k, n := range sourceHits {
			if n > bestN {
				best, bestN = k, n
			}
		}
		res.DetectedSource = best
	}
	for _, k := range projOrder {
		res.Projects = append(res.Projects, *projByKey[k])
	}
	sort.SliceStable(res.Conversations, func(i, j int) bool {
		return res.Conversations[i].CreatedAt.After(res.Conversations[j].CreatedAt)
	})
	return res
}

// readImportPayload 同时兼容 multipart/form-data 上传与 application/json 提交。
func readImportPayload(w http.ResponseWriter, r *http.Request) (source string, files []importFileInput, convKeys []string, projKeys []string, targetProjectID string, warnings []string, errMsg string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBodyBytes)
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxImportBodyBytes); err != nil {
			return "", nil, nil, nil, "", nil, "上传内容超过 32MB 或格式无效"
		}
		source = strings.TrimSpace(r.FormValue("source"))
		targetProjectID = strings.TrimSpace(r.FormValue("targetProjectId"))
		if v := strings.TrimSpace(r.FormValue("conversationKeys")); v != "" {
			_ = json.Unmarshal([]byte(v), &convKeys)
		}
		if v := strings.TrimSpace(r.FormValue("projectKeys")); v != "" {
			_ = json.Unmarshal([]byte(v), &projKeys)
		}
		var raw []struct {
			Name string
			Data []byte
		}
		if r.MultipartForm != nil {
			for _, field := range []string{"files", "file"} {
				for _, fh := range r.MultipartForm.File[field] {
					f, err := fh.Open()
					if err != nil {
						continue
					}
					b, err := io.ReadAll(io.LimitReader(f, maxImportBodyBytes))
					f.Close()
					if err == nil {
						raw = append(raw, struct {
							Name string
							Data []byte
						}{Name: fh.Filename, Data: b})
					}
				}
			}
		}
		if len(raw) == 0 {
			return "", nil, nil, nil, "", nil, "请至少选择一个文件或压缩包"
		}
		files, warnings = expandUploadFiles(raw)
		return
	}

	var in struct {
		Source           string            `json:"source"`
		Files            []importFileInput `json:"files"`
		ConversationKeys []string          `json:"conversationKeys"`
		ProjectKeys      []string          `json:"projectKeys"`
		TargetProjectID  string            `json:"targetProjectId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return "", nil, nil, nil, "", nil, "请求体 JSON 格式错误"
	}
	if len(in.Files) == 0 {
		return "", nil, nil, nil, "", nil, "请提供至少一个待解析文件"
	}
	return strings.TrimSpace(in.Source), in.Files, in.ConversationKeys, in.ProjectKeys, strings.TrimSpace(in.TargetProjectID), nil, ""
}

// POST /import/preview：解析并预览可导入的对话与项目，不落库。
func (s *Server) importPreview(w http.ResponseWriter, r *http.Request) {
	source, files, _, _, _, warns, errMsg := readImportPayload(w, r)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "import.invalid", errMsg)
		return
	}
	parsed := parseImportBundle(files, source)
	parsed.Warnings = append(warns, parsed.Warnings...)

	convs := make([]map[string]any, 0, len(parsed.Conversations))
	chatCountByProj := map[string]int{}
	for _, c := range parsed.Conversations {
		if c.ProjectKey != "" {
			chatCountByProj[c.ProjectKey]++
		}
		preview := ""
		for _, m := range c.Messages {
			if m.Text != "" {
				preview = clipRunes(strings.ReplaceAll(m.Text, "\n", " "), 120)
				break
			}
		}
		convs = append(convs, map[string]any{
			"key":          c.Key,
			"title":        c.Title,
			"source":       c.Source,
			"sourceLabel":  importSourceLabels[c.Source],
			"model":        c.Model,
			"createdAt":    c.CreatedAt,
			"messageCount": len(c.Messages),
			"preview":      preview,
			"projectKey":   c.ProjectKey,
		})
	}
	projs := make([]map[string]any, 0, len(parsed.Projects))
	for _, p := range parsed.Projects {
		fList := make([]map[string]any, 0, len(p.Files))
		for _, f := range p.Files {
			fList = append(fList, map[string]any{"name": f.Name, "size": len(f.Content)})
		}
		projs = append(projs, map[string]any{
			"key":          p.Key,
			"name":         p.Name,
			"goal":         p.Goal,
			"instructions": clipRunes(p.Instructions, 200),
			"fileCount":    len(p.Files),
			"chatCount":    chatCountByProj[p.Key],
			"files":        fList,
		})
	}

	label := importSourceLabels[parsed.DetectedSource]
	if label == "" {
		label = "通用导入"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"detectedSource": parsed.DetectedSource,
		"sourceLabel":    label,
		"warnings":       parsed.Warnings,
		"projects":       projs,
		"conversations":  convs,
	})
}

// POST /import/commit：把预览确认后的项目与对话写入当前组织与当前用户。
func (s *Server) importCommit(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	source, files, convKeys, projKeys, targetProjectID, _, errMsg := readImportPayload(w, r)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "import.invalid", errMsg)
		return
	}
	parsed := parseImportBundle(files, source)

	convAllow := map[string]bool{}
	for _, k := range convKeys {
		convAllow[k] = true
	}
	projAllow := map[string]bool{}
	for _, k := range projKeys {
		projAllow[k] = true
	}

	// 若未显式传 key 列表，默认导入全部解析出的条目
	importAllConvs := len(convAllow) == 0 && len(projAllow) == 0
	importAllProjs := len(convAllow) == 0 && len(projAllow) == 0

	if targetProjectID != "" {
		var ok bool
		_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id=$1::uuid AND owner_id=$2 AND org_id=$3)`, targetProjectID, c.UserID, c.OrgID).Scan(&ok)
		if !ok {
			writeErr(w, http.StatusNotFound, "project.not_found", "指定的目标项目不存在")
			return
		}
	}

	// 套餐上限与手动新建项目、上传文件一致；超出时整次导入都不执行，不会只导入一半
	if g := s.planGate(ctx, c.UserID, c.OrgID); g.planRow != nil {
		newProjects, newBytes := 0, int64(0)
		for _, p := range parsed.Projects {
			if importAllProjs || projAllow[p.Key] {
				newProjects++
				for _, pf := range p.Files {
					newBytes += int64(len(pf.Content))
				}
			}
		}
		if m := g.Limits.MaxProjects; m > 0 && newProjects > 0 && s.countProjects(ctx, c.UserID, c.OrgID)+newProjects > m {
			writeLimitReached(w, "maxProjects", m)
			return
		}
		if m := g.Limits.MaxStorageMB; m > 0 && newBytes > 0 && s.storageBytes(ctx, c.UserID, c.OrgID)+newBytes > int64(m)<<20 {
			writeLimitReached(w, "maxStorageMB", m)
			return
		}
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)

	createdProjIDs := map[string]string{}
	var projectsCreated, chatsCreated, messagesCreated int
	var firstChatID, firstProjectID string

	for _, p := range parsed.Projects {
		if !importAllProjs && !projAllow[p.Key] {
			continue
		}
		var pid string
		err := tx.QueryRow(ctx,
			`INSERT INTO projects (org_id, owner_id, name, instructions, goal) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			c.OrgID, c.UserID, p.Name, p.Instructions, p.Goal).Scan(&pid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "创建项目失败")
			return
		}
		createdProjIDs[p.Key] = pid
		if firstProjectID == "" {
			firstProjectID = pid
		}
		projectsCreated++
		for _, pf := range p.Files {
			txt := pf.Content
			if _, err := tx.Exec(ctx,
				`INSERT INTO files (org_id, owner_id, project_id, name, mime, size, data, text_content)
				 VALUES ($1,$2,$3,$4,'text/markdown',$5,$6,$7)`,
				c.OrgID, c.UserID, pid, pf.Name, len(txt), []byte(txt), txt); err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "写入项目文件失败")
				return
			}
		}
	}

	for _, cv := range parsed.Conversations {
		if !importAllConvs && !convAllow[cv.Key] {
			continue
		}
		if len(cv.Messages) == 0 {
			continue
		}
		var projArg any
		if targetProjectID != "" {
			projArg = targetProjectID
		} else if pid, ok := createdProjIDs[cv.ProjectKey]; ok {
			projArg = pid
		}
		createdAt := cv.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		updatedAt := cv.Messages[len(cv.Messages)-1].CreatedAt
		if updatedAt.IsZero() || updatedAt.Before(createdAt) {
			updatedAt = createdAt
		}
		var chatID string
		err := tx.QueryRow(ctx,
			`INSERT INTO chats (org_id, user_id, project_id, title, created_at, updated_at)
			 VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
			c.OrgID, c.UserID, projArg, cv.Title, createdAt, updatedAt).Scan(&chatID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "创建对话失败")
			return
		}
		if firstChatID == "" {
			firstChatID = chatID
		}
		chatsCreated++
		var parentID *string
		for _, m := range cv.Messages {
			payload := map[string]any{"text": m.Text}
			if m.Reasoning != "" {
				payload["reasoning"] = m.Reasoning
			}
			rawJSON, _ := json.Marshal(payload)
			ts := m.CreatedAt
			if ts.IsZero() {
				ts = createdAt
			}
			var msgID string
			err := tx.QueryRow(ctx,
				`INSERT INTO messages (chat_id, parent_id, role, content, model_slug, status, created_at)
				 VALUES ($1,$2,$3,$4::jsonb,$5,'done',$6) RETURNING id`,
				chatID, parentID, m.Role, rawJSON, nullIfEmpty(m.Model), ts).Scan(&msgID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "写入消息失败")
				return
			}
			idCopy := msgID
			parentID = &idCopy
			messagesCreated++
		}
		if parentID != nil {
			_, _ = tx.Exec(ctx, `UPDATE chats SET current_leaf_id=$2 WHERE id=$1`, chatID, *parentID)
		}
	}

	if projectsCreated == 0 && chatsCreated == 0 {
		writeErr(w, http.StatusBadRequest, "import.empty", "未选中任何可导入的对话或项目")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "import.commit", "import", parsed.DetectedSource, map[string]any{
		"source": parsed.DetectedSource, "projects": projectsCreated, "chats": chatsCreated, "messages": messagesCreated,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"source":          parsed.DetectedSource,
		"projectsCreated": projectsCreated,
		"chatsCreated":    chatsCreated,
		"messagesCreated": messagesCreated,
		"firstChatId":     firstChatID,
		"firstProjectId":  firstProjectID,
	})
}
