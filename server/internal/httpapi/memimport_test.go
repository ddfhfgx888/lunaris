package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// 记忆迁移的接口测试（需要 LUNARIS_TEST_DATABASE_URL）。样例都是 testdata/memimport 下自己构造的小文件。

type miFile struct {
	name string
	data []byte
}

func miPreview(e *env, tok string, files []miFile, text, source string) (int, map[string]any) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		pw, _ := mw.CreateFormFile("file", f.name)
		_, _ = pw.Write(f.data)
	}
	if text != "" {
		_ = mw.WriteField("text", text)
	}
	if source != "" {
		_ = mw.WriteField("source", source)
	}
	mw.Close()
	c, b := e.raw("POST", api5+"/me/memory-import/preview", tok, &buf, mw.FormDataContentType())
	return c, jsonOf[map[string]any](b)
}

func miWait(t *testing.T, e *env, tok, id string) map[string]any {
	t.Helper()
	for i := 0; i < 200; i++ {
		c, b := e.call("GET", api5+"/me/memory-import/"+id, tok, nil)
		if c != 200 {
			t.Fatalf("查询导入: %d %s", c, b)
		}
		m := jsonOf[map[string]any](b)
		if s := m["status"]; s != "parsing" && s != "applying" {
			return m
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("导入超时")
	return nil
}

func miApply(t *testing.T, e *env, tok string, body map[string]any) map[string]any {
	t.Helper()
	c, b := e.call("POST", api5+"/me/memory-import/apply", tok, body)
	if c != 202 {
		t.Fatalf("apply: %d %s", c, b)
	}
	m := miWait(t, e, tok, body["importId"].(string))
	if m["status"] != "done" {
		t.Fatalf("apply 结果: %v", m)
	}
	return m
}

func miFix(t *testing.T, rel string) miFile {
	b := mifix(t, rel)
	return miFile{name: b.name, data: b.data}
}

// ids 取预览里某类条目的 id（可按条件过滤）。
func miIDs(prev map[string]any, kind string, keep func(map[string]any) bool) []string {
	var out []string
	for _, it := range prev[kind].([]any) {
		m := it.(map[string]any)
		if keep == nil || keep(m) {
			out = append(out, m["id"].(string))
		}
	}
	return out
}

func TestMemImportApplyUndo(t *testing.T) {
	e, _, tok := m5Setup(t)
	other := extUser(t, e, tok, "other@x.com")
	// 已有数据：一条记忆、一个同名项目
	e.call("POST", api5+"/memories", tok, map[string]any{"content": "用户喜欢喝乌龙茶"})
	pj := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/projects", tok, map[string]any{"name": "写作助手", "instructions": "旧指令"}))).ID

	c, m := miPreview(e, tok, []miFile{miFix(t, "claude/conversations.json"), miFix(t, "claude/projects.json"), miFix(t, "claude/memories.json")}, "", "claude")
	if c != 200 || m["status"] != "ready" {
		t.Fatalf("预览: %d %v", c, m)
	}
	id := m["id"].(string)
	prev := m["preview"].(map[string]any)
	st := prev["stats"].(map[string]any)
	if st["chats"] != 1.0 || st["projects"] != 2.0 || st["memories"] != 3.0 {
		t.Fatalf("统计: %v", st)
	}
	var dupID string
	for _, it := range prev["memories"].([]any) {
		mm := it.(map[string]any)
		if mm["duplicate"] == true {
			dupID = mm["id"].(string)
		}
	}
	if dupID == "" {
		t.Fatalf("与已有记忆重复的应标出: %v", prev["memories"])
	}
	var writing string
	for _, it := range prev["projects"].([]any) {
		p := it.(map[string]any)
		if p["name"] == "写作助手" {
			writing = p["id"].(string)
			if p["conflictProjectId"] != pj {
				t.Fatalf("同名项目应标出: %v", p)
			}
		}
	}
	// 预览不回传对话全文，只有样例
	if ch := prev["chats"].([]any)[0].(map[string]any); ch["messageCount"] != 3.0 || ch["messages"] != nil {
		t.Fatalf("对话概要: %v", ch)
	}
	if ai := prev["aiDistill"].(map[string]any); ai["available"] != false || ai["defaultEnabled"] != false {
		t.Fatalf("没有编码会话时不提供 AI 提炼: %v", ai)
	}

	// 用户隔离：别人看不到、不能执行、不能撤销
	if c, _ := e.call("GET", api5+"/me/memory-import/"+id, other, nil); c != 404 {
		t.Fatalf("他人查询应 404: %d", c)
	}
	if c, _ := e.call("POST", api5+"/me/memory-import/apply", other, map[string]any{"importId": id, "selections": map[string]any{}}); c != 404 {
		t.Fatalf("他人执行应 404: %d", c)
	}
	if c, _ := e.call("POST", api5+"/me/memory-import/"+id+"/undo", other, nil); c != 404 {
		t.Fatalf("他人撤销应 404: %d", c)
	}
	if c, _ := e.call("POST", api5+"/me/memory-import/apply", tok, map[string]any{"importId": id}); c != 400 {
		t.Fatalf("缺 selections 应 400: %d", c)
	}

	mems := miIDs(prev, "memories", nil) // 连重复的一起勾上，执行时仍应跳过
	editID := miIDs(prev, "memories", func(x map[string]any) bool { return x["duplicate"] != true })[0]
	res := miApply(t, e, tok, map[string]any{"importId": id,
		"selections": map[string]any{"memories": mems, "projects": []string{writing}, "chats": miIDs(prev, "chats", nil)},
		"edits":      map[string]any{"memories": map[string]string{editID: "用户住在海边（已编辑）"}},
		"options":    map[string]any{"projectConflict": "merge"}})
	r := res["result"].(map[string]any)
	if mc := r["memories"].(map[string]any); mc["imported"] != 2.0 || mc["skipped"] != 1.0 {
		t.Fatalf("记忆结果: %v", r)
	}
	if pc := r["projects"].(map[string]any); pc["merged"] != 1.0 || r["files"].(map[string]any)["imported"] != 2.0 {
		t.Fatalf("项目结果: %v", r)
	}
	// 来源筛选
	list := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/memories?source=import:claude", tok, nil))).Data
	if len(list) != 2 || !strings.Contains(fmt.Sprint(list), "已编辑") || list[0]["importId"] != id {
		t.Fatalf("按来源筛选: %v", list)
	}
	if manual := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/memories?source=manual", tok, nil))).Data; len(manual) != 1 {
		t.Fatalf("手动记忆: %v", manual)
	}
	// 合并：指令追加、文件进项目
	pd := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/projects/"+pj, tok, nil)))
	if ins := pd["instructions"].(string); !strings.HasPrefix(ins, "旧指令") || !strings.Contains(ins, "平实的中文") || len(pd["files"].([]any)) != 2 {
		t.Fatalf("合并后的项目: %v", pd)
	}
	// 对话：来源标签、时间保留、消息线性
	var chatID, src string
	var created time.Time
	if err := e.s.DB.QueryRow(t.Context(), `SELECT id::text, source, created_at FROM chats WHERE import_id=$1 AND kind='chat'`, id).Scan(&chatID, &src, &created); err != nil || src != "import:claude" {
		t.Fatalf("导入的对话: %v %s", err, src)
	}
	if !created.Equal(time.Date(2025, 3, 1, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("对话时间应保留: %v", created)
	}
	chat := jsonOf[struct {
		CurrentLeafID string `json:"currentLeafId"`
		Messages      []struct {
			ID, ParentID, Role string
			Content            struct{ Text string }
			CreatedAt          time.Time
		}
	}](mustBody(e.call("GET", api5+"/chats/"+chatID, tok, nil)))
	if len(chat.Messages) != 3 || chat.Messages[0].Role != "user" || !chat.Messages[0].CreatedAt.Equal(time.Date(2025, 3, 1, 8, 0, 1, 0, time.UTC)) {
		t.Fatalf("消息: %+v", chat.Messages)
	}
	for i := 1; i < 3; i++ {
		if chat.Messages[i].ParentID != chat.Messages[i-1].ID {
			t.Fatalf("父子链应线性: %+v", chat.Messages)
		}
	}
	// 不能重复执行
	if c, _ := e.call("POST", api5+"/me/memory-import/apply", tok, map[string]any{"importId": id, "selections": map[string]any{}}); c != 409 {
		t.Fatalf("重复执行应 409: %d", c)
	}
	// 导入记录列表
	if l := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/me/memory-import", tok, nil))).Data; len(l) != 1 || l[0]["status"] != "done" {
		t.Fatalf("导入记录: %v", l)
	}
	if l := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/me/memory-import", other, nil))).Data; len(l) != 0 {
		t.Fatalf("他人的导入记录应为空: %v", l)
	}

	// 撤销：删掉本批创建的数据，恢复合并项目的指令，原有数据不动
	c, b := e.call("POST", api5+"/me/memory-import/"+id+"/undo", tok, nil)
	if c != 200 {
		t.Fatalf("撤销: %d %s", c, b)
	}
	u := jsonOf[struct{ Undone map[string]int }](b).Undone
	if u["memories"] != 2 || u["chats"] != 1 || u["files"] != 2 || u["projects"] != 0 {
		t.Fatalf("撤销计数: %v", u)
	}
	pd = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/projects/"+pj, tok, nil)))
	if pd["instructions"] != "旧指令" || len(pd["files"].([]any)) != 0 {
		t.Fatalf("撤销后的项目: %v", pd)
	}
	if all := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/memories", tok, nil))).Data; len(all) != 1 || all[0]["content"] != "用户喜欢喝乌龙茶" {
		t.Fatalf("撤销后的记忆: %v", all)
	}
	if c, _ := e.call("POST", api5+"/me/memory-import/"+id+"/undo", tok, nil); c != 409 {
		t.Fatalf("重复撤销应 409: %d", c)
	}
}

func TestMemImportCodeProjects(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.call("POST", api5+"/projects", tok, map[string]any{"name": "otter-app"})
	c, m := miPreview(e, tok, []miFile{miFix(t, "claude_code/session.jsonl"), {name: "otter-app/CLAUDE.md", data: mifix(t, "claude_code/otter-app/CLAUDE.md").data},
		{name: ".claude/CLAUDE.md", data: mifix(t, "claude_code/.claude/CLAUDE.md").data}, miFix(t, "codex/rollout-zst-test.jsonl.zst")}, "", "")
	if c != 200 {
		t.Fatalf("预览: %d %v", c, m)
	}
	id := m["id"].(string)
	prev := m["preview"].(map[string]any)
	if st := prev["stats"].(map[string]any); st["sessions"] != 2.0 || st["projects"] != 2.0 || st["assistants"] != 1.0 {
		t.Fatalf("统计: %v", st)
	}
	if f := m["format"]; f != "mixed" {
		t.Fatalf("格式: %v", f)
	}
	res := miApply(t, e, tok, map[string]any{"importId": id,
		"selections": map[string]any{"projects": miIDs(prev, "projects", nil), "chats": miIDs(prev, "chats", nil), "assistants": miIDs(prev, "assistants", nil)},
		"options":    map[string]any{"projectConflict": "rename"}})
	r := res["result"].(map[string]any)
	if r["projects"].(map[string]any)["imported"] != 2.0 || r["chats"].(map[string]any)["imported"] != 2.0 || r["assistants"].(map[string]any)["imported"] != 1.0 {
		t.Fatalf("结果: %v", r)
	}
	var name, ins, src string
	var nchats int
	if err := e.s.DB.QueryRow(t.Context(), `SELECT p.name, p.instructions, p.source, (SELECT count(*) FROM chats c WHERE c.project_id=p.id AND c.kind='chat') FROM projects p WHERE p.import_id=$1 AND p.name LIKE 'otter-app%'`, id).
		Scan(&name, &ins, &src, &nchats); err != nil {
		t.Fatal(err)
	}
	if name != "otter-app（导入）" || !strings.Contains(ins, "Go 1.22") || src != "import:claude_code" || nchats != 1 {
		t.Fatalf("Code 项目: %s %q %s %d", name, ins, src, nchats)
	}
	var code *string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT code::text FROM projects WHERE import_id=$1 AND name='beaver-cli'`, id).Scan(&code)
	if code != nil {
		t.Fatal("导入的 Code 项目不应带执行配置")
	}
	// 撤销后项目（含主对话）、会话、助手全部删除
	c, b := e.call("POST", api5+"/me/memory-import/"+id+"/undo", tok, nil)
	if u := jsonOf[struct{ Undone map[string]int }](b).Undone; c != 200 || u["projects"] != 2 || u["assistants"] != 1 || u["chats"] != 4 {
		t.Fatalf("撤销: %d %s", c, b)
	}
	var left int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM projects WHERE owner_id=(SELECT id FROM users WHERE email='a@x.com')`).Scan(&left)
	if left != 1 {
		t.Fatalf("原有项目应保留: %d", left)
	}
}

// distillUp 只接管 AI 提炼的请求，记录次数。
type distillUp struct {
	mu sync.Mutex
	n  int
}

func (u *distillUp) handle(w http.ResponseWriter, _ *http.Request, body map[string]any) bool {
	ms, _ := body["messages"].([]any)
	if len(ms) == 0 || ms[0].(map[string]any)["content"] != distillSystem {
		return false
	}
	u.mu.Lock()
	u.n++
	u.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"- 提交信息用中文\n- 后端用 Go 编写"}}]}`)
	fmt.Fprintf(w, "data: %s\n\n", `{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20}}`)
	fmt.Fprint(w, "data: [DONE]\n\n")
	return true
}

func (u *distillUp) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.n
}

func TestMemImportAIDistill(t *testing.T) {
	e, _, tok := m5Setup(t)
	user := extUser(t, e, tok, "u@x.com")
	up := &distillUp{}
	e.mu.Lock()
	e.hook = up.handle
	e.mu.Unlock()
	session := miFix(t, "claude_code/session.jsonl")
	preview := func(tk string) (string, map[string]any) {
		c, m := miPreview(e, tk, []miFile{session}, "", "claude_code")
		if c != 200 {
			t.Fatalf("预览: %d %v", c, m)
		}
		return m["id"].(string), m["preview"].(map[string]any)
	}
	id, prev := preview(tok)
	ai := prev["aiDistill"].(map[string]any)
	if ai["available"] != true || ai["defaultEnabled"] != false || ai["model"] != "demo" || ai["estInputTokens"].(float64) <= 0 {
		t.Fatalf("提炼估算: %v", ai)
	}
	chats := miIDs(prev, "chats", nil)
	// 默认不提炼：不调用模型
	if c, b := e.call("POST", api5+"/me/memory-import/apply", tok, map[string]any{"importId": id, "selections": map[string]any{"chats": chats},
		"options": map[string]any{"aiDistill": true}}); c != 400 || !strings.Contains(string(b), "memory_import.confirm_required") {
		t.Fatalf("未确认应 400: %d %s", c, b)
	}
	miApply(t, e, tok, map[string]any{"importId": id, "selections": map[string]any{"chats": chats}})
	if up.count() != 0 {
		t.Fatal("没开 AI 提炼时不应调用模型")
	}
	// 确认后提炼：调用一次，结果写成 dev 类记忆
	id, _ = preview(tok)
	res := miApply(t, e, tok, map[string]any{"importId": id, "selections": map[string]any{"chats": chats}, "options": map[string]any{"aiDistill": true, "aiConfirm": true}})
	if up.count() != 1 {
		t.Fatalf("应调用模型一次: %d", up.count())
	}
	d := res["result"].(map[string]any)["distill"].(map[string]any)
	if d["ok"] != true || d["imported"] != 2.0 {
		t.Fatalf("提炼结果: %v", d)
	}
	list := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/memories?source=import:claude_code", tok, nil))).Data
	if len(list) != 2 || list[0]["category"] != "dev" {
		t.Fatalf("提炼出的记忆: %v", list)
	}
	// 额度：模型收费、余额为 0 → 402，不调用模型，导入保持待确认
	// 提炼用“摘要”默认模型；不指定时回退到最便宜的可用模型，这里固定用 demo
	if c, b := e.call("PUT", api5+"/platform/settings/defaults", tok, map[string]any{"summary": "demo"}); c >= 300 {
		t.Fatalf("设置摘要默认模型: %d %s", c, b)
	}
	mid := modelIDOf(t, e, tok, "demo")
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, tok, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8}); c != 204 {
		t.Fatalf("设置单价: %d %s", c, b)
	}
	uid, uprev := preview(user)
	if est := uprev["aiDistill"].(map[string]any)["estCost"].(float64); est <= 0 {
		t.Fatalf("收费模型应有估算金额: %v", uprev["aiDistill"])
	}
	if c, b := e.call("POST", api5+"/me/memory-import/apply", user, map[string]any{"importId": uid, "selections": map[string]any{"chats": chats},
		"options": map[string]any{"aiDistill": true, "aiConfirm": true}}); c != 402 {
		t.Fatalf("余额不足应 402: %d %s", c, b)
	}
	if up.count() != 1 {
		t.Fatal("余额不足时不应调用模型")
	}
	if st := miWait(t, e, user, uid)["status"]; st != "ready" {
		t.Fatalf("被拒后应仍可确认: %v", st)
	}
}

func TestMemImportLimitsAndPrivacy(t *testing.T) {
	e, _, tok := m5Setup(t)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	const secret = "SECRET-MARKER-7f3a"

	// zip 路径穿越 → 400，不留可执行的导入
	z := miZip(t, map[string]string{"../../escape.json": "[]"})
	if c, m := miPreview(e, tok, []miFile{{name: "x.zip", data: z}}, "", ""); c != 400 || m["code"] != "memory_import.archive_invalid" {
		t.Fatalf("路径穿越: %d %v", c, m)
	}
	// 没内容 / 来源非法
	if c, _ := miPreview(e, tok, nil, "", ""); c != 400 {
		t.Fatalf("空请求应 400: %d", c)
	}
	if c, _ := miPreview(e, tok, nil, "x", "bard"); c != 400 {
		t.Fatalf("非法来源应 400: %d", c)
	}
	old := importLimits
	defer func() { importLimits = old }()
	importLimits.Upload = 100
	if c, m := miPreview(e, tok, []miFile{{name: "big.txt", data: bytes.Repeat([]byte("a"), 200)}}, "", ""); c != 413 || m["code"] != "memory_import.too_large" {
		t.Fatalf("超过上传上限应 413: %d %v", c, m)
	}
	importLimits = old
	// 大文件走后台：202 → 轮询到 ready
	importLimits.SyncParse = 10
	c, m := miPreview(e, tok, nil, "- 我喜欢 "+secret+"\n- 我是一名老师\n- 我喜欢猫", "chatgpt")
	if c != 202 || m["status"] != "parsing" {
		t.Fatalf("后台解析: %d %v", c, m)
	}
	id := m["id"].(string)
	got := miWait(t, e, tok, id)
	importLimits = old
	prev := got["preview"].(map[string]any)
	// 记忆上限：已有 199 条 → 只能再进 1 条
	if _, err := e.s.DB.Exec(context.Background(), `INSERT INTO memories (user_id, content) SELECT id, 'old-' || g FROM users, generate_series(1,199) g WHERE email='a@x.com'`); err != nil {
		t.Fatal(err)
	}
	res := miApply(t, e, tok, map[string]any{"importId": id, "selections": map[string]any{"memories": miIDs(prev, "memories", nil)}})
	mc := res["result"].(map[string]any)["memories"].(map[string]any)
	if mc["imported"] != 1.0 || mc["skipped"] != 2.0 || !strings.Contains(fmt.Sprint(res["result"]), "上限") {
		t.Fatalf("记忆上限: %v", res["result"])
	}
	// 日志与审计只记数量，不记正文
	if strings.Contains(logs.String(), secret) {
		t.Fatal("日志里不应出现导入内容")
	}
	var audit string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT COALESCE(string_agg(detail::text, ' '), '') FROM audit_logs WHERE action LIKE 'memory_import.%'`).Scan(&audit)
	if audit == "" || strings.Contains(audit, secret) {
		t.Fatalf("审计: %q", audit)
	}
	// 结果里不存正文之外的东西：payload 应用后清空
	var payload *string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT payload::text FROM memory_imports WHERE id=$1`, id).Scan(&payload)
	if payload != nil {
		t.Fatal("应用后应清空解析内容")
	}
	// 过期：24 小时前的预览不能再执行
	_, m = miPreview(e, tok, nil, "我喜欢狗", "other")
	id2 := m["id"].(string)
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE memory_imports SET created_at=now()-interval '25 hours' WHERE id=$1`, id2)
	if c, b := e.call("POST", api5+"/me/memory-import/apply", tok, map[string]any{"importId": id2, "selections": map[string]any{}}); c != 409 {
		t.Fatalf("过期应 409: %d %s", c, b)
	}
	var raw json.RawMessage
	_ = e.s.DB.QueryRow(t.Context(), `SELECT to_jsonb(status) FROM memory_imports WHERE id=$1`, id2).Scan(&raw)
	if string(raw) != `"expired"` {
		t.Fatalf("状态: %s", raw)
	}
}
