package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

type threadRow struct {
	ID           string
	Title        string
	Status       string
	ParentChatID string
	Summary      string
	Decision     *struct {
		Question string
		Options  []string
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

func (e *env) newProject(t *testing.T, tok string, body map[string]any) (pid, mainID string) {
	t.Helper()
	c, b := e.call("POST", api5+"/projects", tok, body)
	if c != 201 {
		t.Fatalf("建项目: %d %s", c, b)
	}
	r := jsonOf[struct{ ID, MainChatID string }](b)
	if r.ID == "" || r.MainChatID == "" {
		t.Fatalf("应返回 id 与 mainChatId: %s", b)
	}
	return r.ID, r.MainChatID
}

func (e *env) threads(t *testing.T, tok, pid string) []threadRow {
	t.Helper()
	c, b := e.call("GET", api5+"/projects/"+pid+"/threads", tok, nil)
	if c != 200 {
		t.Fatalf("子线程列表: %d %s", c, b)
	}
	return jsonOf[struct{ Data []threadRow }](b).Data
}

func (e *env) threadByID(t *testing.T, tok, pid, id string) threadRow {
	for _, r := range e.threads(t, tok, pid) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("列表里没有子线程 %s", id)
	return threadRow{}
}

// toolCtx 构造直接调用服务端工具所需的环境（等同于模型在该对话里调用）。
func (e *env) toolCtx(t *testing.T, email, pid, chatID, kind string) (context.Context, *toolEnv) {
	t.Helper()
	var uid, org string
	if err := e.s.DB.QueryRow(context.Background(), `SELECT u.id, m.org_id FROM users u JOIN org_members m ON m.user_id=u.id WHERE u.email=$1`, email).Scan(&uid, &org); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), ctxKey{}, &auth.Claims{UserID: uid, OrgID: org})
	return ctx, &toolEnv{s: e.s, userID: uid, orgID: org, chatID: chatID, projectID: &pid, kind: kind}
}

func TestProjectMainChat(t *testing.T) {
	e, _, tok := m5Setup(t)
	pid, mainID := e.newProject(t, tok, map[string]any{"name": "站点", "goal": "做一个官网", "instructions": "说中文", "icon": "book"})

	// 主对话：kind=main，标题 = 项目名，指向项目
	c, b := e.call("GET", api5+"/chats/"+mainID, tok, nil)
	ch := jsonOf[struct {
		Kind, Title, ProjectID string
		ThreadStatus           *string
	}](b)
	if c != 200 || ch.Kind != "main" || ch.Title != "站点" || ch.ProjectID != pid || ch.ThreadStatus != nil {
		t.Fatalf("主对话不对: %d %s", c, b)
	}
	p := jsonOf[struct {
		Goal, Icon, MainChatID string
		Pinned                 bool
		Code                   json.RawMessage
	}](mustBody(e.call("GET", api5+"/projects/"+pid, tok, nil)))
	if p.Goal != "做一个官网" || p.Icon != "book" || p.Pinned || p.MainChatID != mainID || string(p.Code) != "null" {
		t.Fatalf("项目字段不对: %+v", p)
	}

	// 老项目没有主对话：GET 时惰性创建，且幂等
	var oldID string
	if err := e.s.DB.QueryRow(context.Background(),
		`INSERT INTO projects (org_id,owner_id,name) SELECT org_id,owner_id,'旧项目' FROM projects WHERE id=$1 RETURNING id`, pid).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	m1 := jsonOf[struct{ MainChatID string }](mustBody(e.call("GET", api5+"/projects/"+oldID, tok, nil))).MainChatID
	m2 := jsonOf[struct{ MainChatID string }](mustBody(e.call("GET", api5+"/projects/"+oldID, tok, nil))).MainChatID
	if m1 == "" || m1 != m2 {
		t.Fatalf("老项目应惰性创建且幂等: %q %q", m1, m2)
	}
	var oldID2 string
	_ = e.s.DB.QueryRow(context.Background(),
		`INSERT INTO projects (org_id,owner_id,name) SELECT org_id,owner_id,'旧项目2' FROM projects WHERE id=$1 RETURNING id`, pid).Scan(&oldID2)
	pl := string(mustBody(e.call("GET", api5+"/projects", tok, nil)))
	if strings.Count(pl, `"mainChatId":null`) != 0 || strings.Count(pl, `"mainChatId"`) != 3 {
		t.Fatalf("列表里每个项目都应有 mainChatId: %s", pl)
	}

	// 普通对话列表排除 main / thread；kinds=all 才包含
	normal := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{"projectId": pid}))).ID
	e.s.DB.Exec(context.Background(), `INSERT INTO chats (org_id,user_id,title,project_id,kind,parent_chat_id,thread_status) SELECT org_id,user_id,'T',project_id,'thread',id,'idle' FROM chats WHERE id=$1`, mainID)
	list := string(mustBody(e.call("GET", api5+"/chats", tok, nil)))
	if !strings.Contains(list, normal) || strings.Contains(list, mainID) || strings.Contains(list, `"title":"T"`) || !strings.Contains(list, `"kind":"chat"`) {
		t.Fatalf("默认列表应只含普通对话: %s", list)
	}
	list = string(mustBody(e.call("GET", api5+"/chats?projectId="+pid, tok, nil)))
	if strings.Count(list, `"id"`) != 1 {
		t.Fatalf("按项目过滤也应排除 main/thread: %s", list)
	}
	list = string(mustBody(e.call("GET", api5+"/chats?projectId="+pid+"&kinds=all", tok, nil)))
	if !strings.Contains(list, mainID) || !strings.Contains(list, `"kind":"thread"`) || strings.Count(list, `"id"`) != 3 {
		t.Fatalf("kinds=all 应包含 main 与 thread: %s", list)
	}
	pl = string(mustBody(e.call("GET", api5+"/projects", tok, nil)))
	if !strings.Contains(pl, `"chatCount":1`) {
		t.Fatalf("chatCount 只算普通对话: %s", pl)
	}

	// PATCH：goal / icon / pinned / code（null 清除）
	if c, b := e.call("PATCH", api5+"/projects/"+pid, tok, map[string]any{"goal": "新目标", "icon": "code", "pinned": true,
		"code": map[string]any{"environment": "cloud", "repo": "https://github.com/a/b.git", "branch": "main"}}); c != 204 {
		t.Fatalf("patch: %d %s", c, b)
	}
	p2 := jsonOf[struct {
		Goal, Icon string
		Pinned     bool
		Code       *codeSession
	}](mustBody(e.call("GET", api5+"/projects/"+pid, tok, nil)))
	if p2.Goal != "新目标" || p2.Icon != "code" || !p2.Pinned || p2.Code == nil || p2.Code.Environment != "cloud" || p2.Code.Permission != "ask" || p2.Code.Repo == "" {
		t.Fatalf("patch 结果不对: %+v", p2)
	}
	e.call("PATCH", api5+"/projects/"+pid, tok, map[string]any{"name": "新名字"})
	if jsonOf[struct{ Title string }](mustBody(e.call("GET", api5+"/chats/"+mainID, tok, nil))).Title != "新名字" {
		t.Fatal("主对话标题应跟随项目名")
	}
	p2 = jsonOf[struct {
		Goal, Icon string
		Pinned     bool
		Code       *codeSession
	}](mustBody(e.call("GET", api5+"/projects/"+pid, tok, nil)))
	if p2.Code == nil || p2.Goal != "新目标" {
		t.Fatalf("不带 code 的 patch 不应改 code: %+v", p2)
	}
	e.call("PATCH", api5+"/projects/"+pid, tok, map[string]any{"code": nil})
	if p3 := jsonOf[struct{ Code *codeSession }](mustBody(e.call("GET", api5+"/projects/"+pid, tok, nil))); p3.Code != nil {
		t.Fatalf("code:null 应清除: %+v", p3)
	}
	// 校验
	for _, body := range []map[string]any{
		{"icon": strings.Repeat("x", 33)},
		{"code": map[string]any{"environment": "mars"}},
		{"code": map[string]any{"environment": "cloud", "repo": "git@github.com:a/b.git"}},
	} {
		if c, _ := e.call("PATCH", api5+"/projects/"+pid, tok, body); c != 400 {
			t.Fatalf("应 400: %v", body)
		}
	}
	if c, _ := e.call("POST", api5+"/projects", tok, map[string]any{"name": "x", "code": map[string]any{"environment": "mars"}}); c != 400 {
		t.Fatal("创建时 code 非法应 400")
	}
	if c, _ := e.call("POST", api5+"/projects", tok, map[string]any{"name": "x", "icon": strings.Repeat("字", 33)}); c != 400 {
		t.Fatal("icon 超长应 400")
	}

	// 删除项目：主对话与子线程一起删，普通对话保留
	e.call("DELETE", api5+"/projects/"+pid, tok, nil)
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats WHERE kind<>'chat' AND (project_id IS NULL OR id=$1)`, mainID).Scan(&n)
	if n != 0 {
		t.Fatalf("删除项目后不应残留主对话/子线程: %d", n)
	}
	if c, _ := e.call("GET", api5+"/chats/"+normal, tok, nil); c != 200 {
		t.Fatal("普通对话应保留")
	}
}

func TestSpawnThread(t *testing.T) {
	e, _, tok := m5Setup(t)
	pid, mainID := e.newProject(t, tok, map[string]any{"name": "站点"})
	e.mu.Lock()
	e.gate = make(chan struct{})
	// 子线程与主对话并发请求上游，主对话的后续轮次可能晚于子线程：不能只看最后一个请求
	var sawThread atomic.Bool
	e.hook = func(_ http.ResponseWriter, _ *http.Request, body map[string]any) bool {
		if contains(toolNames(body), "request_decision") {
			sawThread.Store(true)
		}
		return false
	}
	e.mu.Unlock()
	gateOpen := false
	open := func() {
		if !gateOpen {
			gateOpen = true
			e.mu.Lock()
			close(e.gate)
			e.mu.Unlock()
		}
	}
	defer open()

	// 总助手有项目工具；普通项目对话只有 save_to_library
	out := e.streamChat(tok, mainID, map[string]any{"text": "spawnit", "model": "demo"}, nil)
	names := toolNames(e.last())
	for _, w := range []string{"spawn_thread", "list_threads", "thread_result", "save_to_library"} {
		if !contains(names, w) {
			t.Fatalf("主对话应提供 %s: %v", w, names)
		}
	}
	if contains(names, "request_decision") {
		t.Fatal("主对话不提供 request_decision")
	}
	if !strings.Contains(systemOf(e.last()), "总助手") || !strings.Contains(out, `threadId`) {
		t.Fatalf("应返回 threadId 且系统提示含总助手指引:\n%s", out)
	}
	th := e.threads(t, tok, pid)
	if len(th) != 1 || th[0].Title != "子任务" || th[0].ParentChatID != mainID {
		t.Fatalf("应有一个挂在主对话下的子线程: %+v", th)
	}
	tid := th[0].ID
	if th[0].Status != "running" {
		t.Fatalf("门没开，子线程应在 running: %+v", th[0])
	}
	// 子线程是普通聊天：首条用户消息 = task，kind=thread
	waitFor(t, "子线程写入用户消息", func() bool {
		return strings.Contains(string(mustBody(e.call("GET", api5+"/chats/"+tid, tok, nil))), "blocktask 调研一下")
	})
	g := jsonOf[struct {
		Kind, ParentChatID, ThreadStatus, ProjectID string
		CurrentLeafID                               *string
		Messages                                    []map[string]any
	}](mustBody(e.call("GET", api5+"/chats/"+tid, tok, nil)))
	if g.Kind != "thread" || g.ParentChatID != mainID || g.ThreadStatus != "running" || g.ProjectID != pid {
		t.Fatalf("子线程详情不对: %+v", g)
	}
	if g.CurrentLeafID == nil || *g.CurrentLeafID == "" || len(g.Messages) == 0 {
		t.Fatalf("运行中的子线程应立即返回 currentLeafId 与消息，避免前端白屏: leaf=%v msgs=%d", g.CurrentLeafID, len(g.Messages))
	}
	if strings.Contains(string(mustBody(e.call("GET", api5+"/chats", tok, nil))), tid) {
		t.Fatal("子线程不应出现在普通对话列表")
	}
	// 子线程里有 request_decision 与 spawn_thread
	waitFor(t, "子线程请求上游", sawThread.Load)

	// running → idle，摘要 = 最后回复
	open()
	waitFor(t, "子线程完成", func() bool { return e.threadByID(t, tok, pid, tid).Status == "idle" })
	row := e.threadByID(t, tok, pid, tid)
	if row.Summary != "ok" || row.Decision != nil {
		t.Fatalf("摘要应为回复前 300 字: %+v", row)
	}
	e.streamChat(tok, mainID, map[string]any{"text": "listit", "model": "demo"}, nil)
	if lb := string(mustBody(e.call("GET", api5+"/chats/"+mainID, tok, nil))); !strings.Contains(lb, tid) || !strings.Contains(lb, `status`) {
		t.Fatalf("list_threads 应返回子线程: %s", lb)
	}
	out = e.streamChat(tok, mainID, map[string]any{"text": "resultit " + tid, "model": "demo"}, nil)
	if !strings.Contains(out, `result`) || !strings.Contains(out, "TOOLRESULT") {
		t.Fatalf("thread_result:\n%s", out)
	}
	ctx, menv := e.toolCtx(t, "a@x.com", pid, mainID, "main")
	res, err := threadResultTool.run(ctx, menv, json.RawMessage(`{"threadId":"`+tid+`"}`))
	var tr struct{ Status, Result, Title string }
	_ = json.Unmarshal([]byte(res), &tr)
	if err != nil || tr.Status != "idle" || tr.Result != "ok" || tr.Title != "子任务" {
		t.Fatalf("thread_result: %v %s", err, res)
	}
	if _, err := threadResultTool.run(ctx, menv, json.RawMessage(`{"threadId":"`+mainID+`"}`)); err == nil {
		t.Fatal("thread_result 只能读子线程")
	}
	lres, _ := listThreadsTool.run(ctx, menv, nil)
	var ll []map[string]string
	_ = json.Unmarshal([]byte(lres), &ll)
	if len(ll) != 1 || ll[0]["status"] != "idle" || ll[0]["summary"] != "ok" || ll[0]["id"] != tid {
		t.Fatalf("list_threads: %s", lres)
	}

	// 并发上限：同一项目最多 4 个同时运行
	e.mu.Lock()
	e.gate = make(chan struct{})
	e.mu.Unlock()
	gateOpen = false
	for i := 0; i < 4; i++ {
		if _, err := spawnThreadTool.run(ctx, menv, json.RawMessage(`{"title":"并行","task":"blocktask `+string(rune('a'+i))+`"}`)); err != nil {
			t.Fatalf("第 %d 个应成功: %v", i+1, err)
		}
	}
	if _, err := spawnThreadTool.run(ctx, menv, json.RawMessage(`{"title":"超出","task":"blocktask e"}`)); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("第 5 个应因上限失败: %v", err)
	}
	if _, err := spawnThreadTool.run(ctx, menv, json.RawMessage(`{"title":"x"}`)); err == nil {
		t.Fatal("缺 task 应失败")
	}
	if n := len(e.threads(t, tok, pid)); n != 5 {
		t.Fatalf("上限失败不应创建子线程，共 %d", n)
	}
	open()
	waitFor(t, "全部完成", func() bool {
		for _, r := range e.threads(t, tok, pid) {
			if r.Status != "idle" {
				return false
			}
		}
		return true
	})
	waitFor(t, "名额归还", func() bool {
		_, err := spawnThreadTool.run(ctx, menv, json.RawMessage(`{"title":"又一个","task":"hello"}`))
		return err == nil
	})

	waitFor(t, "后台子线程收尾", func() bool {
		for _, r := range e.threads(t, tok, pid) {
			if r.Status != "idle" {
				return false
			}
		}
		return true
	})
	// 项目里的普通对话：只有 save_to_library
	normal := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{"projectId": pid}))).ID
	e.streamChat(tok, normal, map[string]any{"text": "hi", "model": "demo"}, nil)
	if names := toolNames(e.last()); !contains(names, "save_to_library") || contains(names, "spawn_thread") || contains(names, "list_threads") || contains(names, "request_decision") {
		t.Fatalf("普通项目对话只应有 save_to_library: %v", names)
	}
	// 不在项目里的对话没有任何项目工具
	e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "hi", "model": "demo"}, nil)
	if names := toolNames(e.last()); contains(names, "save_to_library") || contains(names, "spawn_thread") {
		t.Fatalf("非项目对话不应有项目工具: %v", names)
	}
}

func TestThreadDecisionAndResolve(t *testing.T) {
	e, _, tok := m5Setup(t)
	pid, mainID := e.newProject(t, tok, map[string]any{"name": "站点"})
	ctx, menv := e.toolCtx(t, "a@x.com", pid, mainID, "main")
	res, err := spawnThreadTool.run(ctx, menv, json.RawMessage(`{"title":"要决策","task":"decideit 请问"}`))
	if err != nil {
		t.Fatal(err)
	}
	tid := jsonOf[struct{ ThreadID string }]([]byte(res)).ThreadID

	// request_decision → waiting，本轮结束（只请求了一次上游工具调用 + 无后续总结）
	waitFor(t, "waiting", func() bool { return e.threadByID(t, tok, pid, tid).Status == "waiting" })
	row := e.threadByID(t, tok, pid, tid)
	if row.Decision == nil || row.Decision.Question != "用A还是B?" || strings.Join(row.Decision.Options, ",") != "A,B" || row.Summary != "用A还是B?" {
		t.Fatalf("decision 不对: %+v", row)
	}
	time.Sleep(100 * time.Millisecond)
	if e.threadByID(t, tok, pid, tid).Status != "waiting" {
		t.Fatal("生成结束后应保持 waiting")
	}
	chat := string(mustBody(e.call("GET", api5+"/chats/"+tid, tok, nil)))
	if !strings.Contains(chat, `"threadStatus":"waiting"`) || !strings.Contains(chat, `"decision":{`) || !strings.Contains(chat, "用A还是B?") {
		t.Fatalf("聊天详情应有等待状态与问题: %s", chat)
	}
	if !contains(toolNames(e.last()), "request_decision") {
		t.Fatal("子线程应提供 request_decision")
	}

	// 用户在子线程里回复：回到 running → idle
	e.mu.Lock()
	e.gate = make(chan struct{})
	e.mu.Unlock()
	done := make(chan string, 1)
	go func() { done <- e.streamChat(tok, tid, map[string]any{"text": "blocktask 选A", "model": "demo"}, nil) }()
	waitFor(t, "回复后变 running", func() bool { return e.threadByID(t, tok, pid, tid).Status == "running" })
	if r := e.threadByID(t, tok, pid, tid); r.Decision != nil {
		t.Fatalf("running 时不应有 decision: %+v", r)
	}
	e.mu.Lock()
	close(e.gate)
	e.mu.Unlock()
	<-done
	waitFor(t, "回到 idle", func() bool { return e.threadByID(t, tok, pid, tid).Status == "idle" })

	// resolve
	if c, b := e.call("POST", api5+"/chats/"+tid+"/resolve", tok, map[string]any{"resolved": true}); c != 200 {
		t.Fatalf("resolve: %d %s", c, b)
	}
	if e.threadByID(t, tok, pid, tid).Status != "resolved" {
		t.Fatal("应为 resolved")
	}
	// 给 resolved 的子线程发消息：自动回到 running，结束后 idle
	e.streamChat(tok, tid, map[string]any{"text": "再看一眼", "model": "demo"}, nil)
	if e.threadByID(t, tok, pid, tid).Status != "idle" {
		t.Fatalf("resolved 收到消息后应回到 idle: %+v", e.threadByID(t, tok, pid, tid))
	}
	e.call("POST", api5+"/chats/"+tid+"/resolve", tok, map[string]any{"resolved": true})
	if c, _ := e.call("POST", api5+"/chats/"+tid+"/resolve", tok, map[string]any{"resolved": false}); c != 200 || e.threadByID(t, tok, pid, tid).Status != "idle" {
		t.Fatal("resolved=false 应置 idle")
	}
	if c, b := e.call("POST", api5+"/chats/"+mainID+"/resolve", tok, map[string]any{"resolved": true}); c != 400 || errCode(b) != "chat.not_thread" {
		t.Fatalf("非子线程应 400: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/chats/"+tid+"/resolve", tok, map[string]any{}); c != 400 {
		t.Fatal("缺 resolved 应 400")
	}

	// 子线程里的工具确认等待期间算 waiting
	mcpSrv := fakeMCP(t)
	defer mcpSrv.Close()
	c, b := e.call("POST", api5+"/mcp", tok, map[string]any{"name": "demo", "url": mcpSrv.URL, "headers": map[string]string{"Authorization": "Bearer mcp-secret"}})
	if c != 201 {
		t.Fatalf("安装 MCP: %d %s", c, b)
	}
	mcpID := jsonOf[struct{ ID string }](b).ID
	yes := true
	sawWaiting := ""
	s := e.streamChat(tok, tid, map[string]any{"text": "use mcp", "model": "demo", "mcpIds": []string{mcpID}}, func(string) *bool {
		sawWaiting = e.threadByID(t, tok, pid, tid).Status
		return &yes
	})
	if sawWaiting != "waiting" || !strings.Contains(s, "TOOLRESULT:echo: hi") {
		t.Fatalf("确认期间应为 waiting（得到 %q）:\n%s", sawWaiting, s)
	}
	if r := e.threadByID(t, tok, pid, tid); r.Status != "idle" {
		t.Fatalf("确认结束后应恢复: %+v", r)
	}

	// 他人隔离
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	tok2 := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"}))).AccessToken
	if c, _ := e.call("POST", api5+"/chats/"+tid+"/resolve", tok2, map[string]any{"resolved": true}); c != 404 {
		t.Fatal("他人 resolve 应 404")
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid+"/threads", tok2, nil); c != 404 {
		t.Fatal("他人看子线程应 404")
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid+"/library", tok2, nil); c != 404 {
		t.Fatal("他人看文件库应 404")
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid+"/library/artifact?chatId="+mainID+"&identifier=a1", tok2, nil); c != 404 {
		t.Fatal("他人读产物应 404")
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid, tok2, nil); c != 404 {
		t.Fatal("他人读项目应 404")
	}
}

func TestSaveToLibraryAndLibrary(t *testing.T) {
	e, _, tok := m5Setup(t)
	pid, mainID := e.newProject(t, tok, map[string]any{"name": "站点"})
	files := func() []map[string]any {
		return jsonOf[struct{ Files []map[string]any }](mustBody(e.call("GET", api5+"/projects/"+pid, tok, nil))).Files
	}

	e.streamChat(tok, mainID, map[string]any{"text": "savefirst", "model": "demo"}, nil)
	if f := files(); len(f) != 1 || f[0]["name"] != "notes/a.md" || f[0]["readable"] != true || f[0]["mime"] != "text/markdown" {
		t.Fatalf("应保存为项目文件: %v", f)
	}
	fid := files()[0]["id"].(string)
	// 同名覆盖
	e.streamChat(tok, mainID, map[string]any{"text": "savesecond", "model": "demo"}, nil)
	if f := files(); len(f) != 1 || f[0]["id"] != fid || f[0]["size"] != float64(2) {
		t.Fatalf("同名应覆盖更新而不是新增: %v", f)
	}
	if c, b := e.call("GET", api5+"/files/"+fid, tok, nil); c != 200 || string(b) != "v2" {
		t.Fatalf("下载内容: %d %q", c, b)
	}
	// 覆盖后的文本进入系统提示
	e.streamChat(tok, mainID, map[string]any{"text": "hi", "model": "demo"}, nil)
	if sp := systemOf(e.last()); !strings.Contains(sp, "notes/a.md") || !strings.Contains(sp, "v2") {
		t.Fatalf("文件库内容应进上下文: %q", sp)
	}

	// 路径安全
	out := e.streamChat(tok, mainID, map[string]any{"text": "savebad", "model": "demo"}, nil)
	if !strings.Contains(out, "路径无效") || len(files()) != 1 {
		t.Fatalf("../ 路径应被拒绝:\n%s", out)
	}
	ctx, menv := e.toolCtx(t, "a@x.com", pid, mainID, "main")
	for _, p := range []string{"/etc/passwd", "a/../../b", "..", "", "a/../.."} {
		raw, _ := json.Marshal(map[string]string{"path": p, "content": "x"})
		if _, err := saveToLibraryTool.run(ctx, menv, raw); err == nil {
			t.Errorf("路径 %q 应被拒绝", p)
		}
	}
	big, _ := json.Marshal(map[string]string{"path": "big.txt", "content": strings.Repeat("a", libraryFileMax+1)})
	if _, err := saveToLibraryTool.run(ctx, menv, big); err == nil {
		t.Fatal("超过 1MB 应被拒绝")
	}
	if res, err := saveToLibraryTool.run(ctx, menv, json.RawMessage(`{"path":".\\sub\\b.txt","content":"x"}`)); err != nil || !strings.Contains(res, "sub/b.txt") {
		t.Fatalf("反斜杠应规范为 /: %v %s", err, res)
	}
	if len(files()) != 2 {
		t.Fatalf("文件数: %v", files())
	}

	// Library：文件 + artifact
	e.streamChat(tok, mainID, map[string]any{"text": "makeart", "model": "demo"}, nil)
	other := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{"projectId": pid}))).ID
	e.streamChat(tok, other, map[string]any{"text": "makeart", "model": "demo"}, nil)
	e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "makeart", "model": "demo"}, nil) // 项目外的不算
	lib := jsonOf[struct {
		Data []struct {
			ID, Kind, Name, Mime, ChatID, Identifier string
			Size                                     int
			Readable                                 bool
			UpdatedAt                                string
		}
	}](mustBody(e.call("GET", api5+"/projects/"+pid+"/library", tok, nil))).Data
	nf, na := 0, 0
	var art struct{ ChatID, Identifier string }
	names := map[string]bool{}
	for _, it := range lib {
		names[it.Name] = true
		if it.UpdatedAt == "" || it.ID == "" {
			t.Fatalf("缺字段: %+v", it)
		}
		switch it.Kind {
		case "file":
			nf++
			if it.ChatID != "" {
				t.Fatal("文件不应带 chatId")
			}
		case "artifact":
			na++
			if it.Size != 5 || it.Mime != "text/html" || it.Identifier != "a1" || !strings.HasPrefix(it.Name, "Artifacts/Demo-Page") || !strings.HasSuffix(it.Name, ".html") {
				t.Fatalf("artifact 项不对: %+v", it)
			}
			if it.ChatID == mainID {
				art.ChatID, art.Identifier = it.ChatID, it.Identifier
			}
		}
	}
	if nf != 2 || na != 2 || len(names) != 4 || art.ChatID == "" {
		t.Fatalf("Library 应含 2 个文件与项目内 2 个 artifact（名字不重复）: %+v", lib)
	}
	c, b := e.call("GET", api5+"/projects/"+pid+"/library/artifact?chatId="+art.ChatID+"&identifier="+art.Identifier, tok, nil)
	got := jsonOf[struct{ Title, Type, Content string }](b)
	if c != 200 || got.Title != "Demo/Page" || got.Type != "html" || got.Content != "hello" {
		t.Fatalf("读取 artifact: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid+"/library/artifact?chatId="+art.ChatID+"&identifier=nope", tok, nil); c != 404 {
		t.Fatal("不存在的 artifact 应 404")
	}
	if c, _ := e.call("GET", api5+"/projects/"+pid+"/library/artifact?chatId="+art.ChatID, tok, nil); c != 400 {
		t.Fatal("缺 identifier 应 400")
	}
}

func TestCodeInheritsProject(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{}
	e.codeSandbox(t, tok, rt)
	pid, _ := e.newProject(t, tok, map[string]any{"name": "站点", "instructions": "总是说中文",
		"code": map[string]any{"environment": "cloud", "permission": "auto"}})
	for name, content := range map[string]string{"src/b.go": "package b", "readme.md": "# hi"} {
		if c, b := e.upload(api5+"/projects/"+pid+"/files", tok, name, "text/plain", []byte(content)); c != 201 {
			t.Fatalf("上传: %d %s", c, b)
		}
	}
	// 上传时 multipart 的文件名会被 filepath.Base 处理；用 path 字段保留目录由 TestProjectPage 覆盖，这里直接改库里的名字
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE files SET name='src/b.go' WHERE name='b.go'`); err != nil {
		t.Fatal(err)
	}

	// 没传 code：沿用项目的 code
	c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "projectId": pid})
	cs := jsonOf[chatInfo](b)
	if c != 201 || cs.Code == nil || cs.Code.Environment != "cloud" || cs.Code.Permission != "auto" || cs.Code.Dir == "" {
		t.Fatalf("应继承项目 code: %d %s", c, b)
	}
	// 项目文件写进会话目录
	rt.mu.Lock()
	var gotB, gotR bool
	for p, v := range rt.files {
		if p == cs.Code.Dir+"/src/b.go" && v == "package b" {
			gotB = true
		}
		if p == cs.Code.Dir+"/readme.md" && v == "# hi" {
			gotR = true
		}
	}
	rt.mu.Unlock()
	if !gotB || !gotR {
		t.Fatalf("项目文件应写入 %s: %v", cs.Code.Dir, rt.files)
	}
	// 项目指令与资料进入 Code 会话的系统提示
	e.streamChat(tok, cs.ID, map[string]any{"text": "hi", "model": "demo"}, nil)
	sp := systemOf(e.last())
	if !strings.Contains(sp, "总是说中文") || !strings.Contains(sp, "package b") || !strings.Contains(sp, "编码助手") {
		t.Fatalf("Code 会话应带项目指令与资料: %q", sp)
	}
	if names := toolNames(e.last()); contains(names, "spawn_thread") || contains(names, "save_to_library") {
		t.Fatalf("Code 会话不提供项目工具: %v", names)
	}

	// 传了 code 以传的为准
	c, b = e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "projectId": pid, "code": map[string]any{"environment": "local"}})
	if o := jsonOf[chatInfo](b); c != 201 || o.Code == nil || o.Code.Environment != "local" {
		t.Fatalf("显式 code 优先: %d %s", c, b)
	}
	// 项目没有 code：400
	pid2, _ := e.newProject(t, tok, map[string]any{"name": "无 code"})
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "projectId": pid2}); c != 400 || errCode(b) != "request.invalid" || !strings.Contains(string(b), "code.environment") {
		t.Fatalf("项目没有 code 应 400: %d %s", c, b)
	}
	// 别人的项目不能借用其 code
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	tok2 := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"}))).AccessToken
	if c, _ := e.call("POST", api5+"/chats", tok2, map[string]any{"mode": "code", "projectId": pid}); c != 400 {
		t.Fatal("他人项目的 code 不应被继承")
	}
}
