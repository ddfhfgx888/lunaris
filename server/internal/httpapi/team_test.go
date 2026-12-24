package httpapi

import (
	"archive/zip"
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type teamUser struct {
	t       *testing.T
	e       *env
	email   string
	tok     string
	refresh string
}

func (u *teamUser) must(want int, method, path string, body any) []byte {
	u.t.Helper()
	code, b := u.e.call(method, "/api/v1"+path, u.tok, body)
	if code != want {
		u.t.Fatalf("%s %s %s: 期望 %d，得到 %d %s", u.email, method, path, want, code, b)
	}
	return b
}

func (u *teamUser) switchOrg(org string) {
	u.t.Helper()
	b := u.must(200, "POST", "/auth/switch-org", map[string]string{"orgId": org, "refreshToken": u.refresh})
	tp := jsonOf[tokenPair](b)
	u.tok, u.refresh = tp.AccessToken, tp.RefreshToken
}

// waitDoc 等文档处理结束。
func (u *teamUser) waitDoc(kb, doc string) (status, msg string) {
	u.t.Helper()
	for range 100 {
		var list struct {
			Data []struct{ ID, Status, Error string }
		}
		list = jsonOf[struct {
			Data []struct{ ID, Status, Error string }
		}](u.must(200, "GET", "/team/kbs/"+kb+"/documents", nil))
		for _, d := range list.Data {
			if d.ID == doc && (d.Status == "ready" || d.Status == "error") {
				return d.Status, d.Error
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	u.t.Fatal("文档处理超时")
	return
}

type idOnly struct{ ID string }

func TestTeamCollaborationAndKnowledge(t *testing.T) {
	e, up := newEnv(t)
	// 假向量服务：两个维度分别代表“苹果”和“火箭”
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		if !strings.HasSuffix(r.URL.Path, "/embeddings") {
			return false
		}
		var data []map[string]any
		for i, in := range body["input"].([]any) {
			s := in.(string)
			data = append(data, map[string]any{"index": i, "embedding": []float64{
				0.01 + float64(strings.Count(s, "苹果")), 0.01 + float64(strings.Count(s, "火箭"))}})
		}
		writeJSON(w, 200, map[string]any{"data": data, "usage": map[string]any{"prompt_tokens": 5}})
		return true
	}
	user := func(email string) *teamUser {
		code, b := e.call("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": "password1"})
		if code != 201 {
			t.Fatalf("注册 %s: %d %s", email, code, b)
		}
		tp := jsonOf[tokenPair](b)
		return &teamUser{t: t, e: e, email: email, tok: tp.AccessToken, refresh: tp.RefreshToken}
	}
	root := user("root@x.com")
	ch := jsonOf[idOnly](root.must(201, "POST", "/platform/channels", map[string]any{"name": "c", "baseUrl": up, "keys": []string{"sk-test"}}))
	root.must(201, "POST", "/platform/models", map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})

	boss, amy, eve := user("boss@x.com"), user("amy@x.com"), user("eve@x.com")

	// ---------- 建团队与邀请 ----------
	team := jsonOf[idOnly](boss.must(201, "POST", "/orgs", map[string]string{"name": "研发"}))
	boss.switchOrg(team.ID)
	e.giveTeam(t, team.ID, 10, 30)
	inv := jsonOf[struct{ Token string }](boss.must(201, "POST", "/console/invitations", map[string]any{}))
	amy.must(200, "POST", "/invitations/accept", map[string]string{"token": inv.Token})
	amyPersonal := amy.tok
	amy.switchOrg(team.ID)
	info := jsonOf[struct {
		Members            []struct{ Email string }
		CanManageKnowledge bool
		KnowledgeReady     bool
	}](amy.must(200, "GET", "/team", nil))
	if len(info.Members) != 2 || info.CanManageKnowledge || info.KnowledgeReady {
		t.Fatalf("团队概览不对: %+v", info)
	}
	// 局外人有自己的团队
	other := jsonOf[idOnly](eve.must(201, "POST", "/orgs", map[string]string{"name": "别家"}))
	eve.switchOrg(other.ID)
	e.giveTeam(t, other.ID, 5, 30)

	// ---------- 知识库 ----------
	amy.must(403, "POST", "/team/kbs", map[string]string{"name": "x"})
	kb := jsonOf[idOnly](boss.must(201, "POST", "/team/kbs", map[string]string{"name": "手册"}))
	docs := "/team/kbs/" + kb.ID + "/documents"
	if code, b := e.upload("/api/v1"+docs, boss.tok, "a.md", "text/markdown", []byte("苹果")); code != 400 || !bytes.Contains(b, []byte("kb.no_embedding_model")) {
		t.Fatalf("没有向量模型应拒绝: %d %s", code, b)
	}
	root.must(201, "POST", "/platform/models", map[string]any{"slug": "emb", "channelId": ch.ID, "upstreamName": "e", "capabilities": []string{"embedding"}})
	if code, _ := e.upload("/api/v1"+docs, amy.tok, "a.md", "text/markdown", []byte("苹果")); code != 403 {
		t.Fatalf("成员不能上传: %d", code)
	}
	if code, _ := e.upload("/api/v1"+docs, boss.tok, "a.exe", "application/octet-stream", []byte("MZ")); code != 400 {
		t.Fatalf("不支持的格式应拒绝: %d", code)
	}
	upload := func(name, text string) string {
		code, b := e.upload("/api/v1"+docs, boss.tok, name, "text/markdown", []byte(text))
		if code != 201 {
			t.Fatalf("上传 %s: %d %s", name, code, b)
		}
		id := jsonOf[idOnly](b).ID
		if st, msg := boss.waitDoc(kb.ID, id); st != "ready" {
			t.Fatalf("处理 %s: %s %s", name, st, msg)
		}
		return id
	}
	upload("fruit.md", "苹果报销流程：苹果采购走蓝色单据。")
	upload("space.md", "火箭发射流程：火箭点火前要三人确认。")
	hits := jsonOf[struct{ Data []kbHit }](amy.must(200, "POST", "/team/kbs/"+kb.ID+"/search", map[string]string{"query": "火箭怎么发射"}))
	if len(hits.Data) != 2 || hits.Data[0].Doc != "space.md" {
		t.Fatalf("检索排序不对: %+v", hits.Data)
	}
	// 局外人看不到，也引用不了
	eve.must(404, "GET", docs, nil)
	eve.must(404, "POST", "/team/kbs/"+kb.ID+"/search", map[string]string{"query": "火箭"})
	eve.must(400, "POST", "/chats", map[string]any{"kbIds": []string{kb.ID}})
	eveChat := jsonOf[idOnly](eve.must(201, "POST", "/chats", map[string]any{}))
	eve.must(400, "PATCH", "/chats/"+eveChat.ID, map[string]any{"kbIds": []string{kb.ID}})
	// 个人空间里不能引用团队知识库
	if code, b := e.call("POST", "/api/v1/chats", amyPersonal, map[string]any{"kbIds": []string{kb.ID}}); code != 400 {
		t.Fatalf("个人空间引用团队知识库应拒绝: %d %s", code, b)
	}

	// ---------- 对话中引用 ----------
	chat := jsonOf[idOnly](amy.must(201, "POST", "/chats", map[string]any{"kbIds": []string{kb.ID}}))
	msgs := "/chats/" + chat.ID + "/messages"
	sse := string(amy.must(200, "POST", msgs, map[string]any{"text": "火箭发射要几个人确认", "model": "demo"}))
	if !strings.Contains(sse, "knowledge_search") || !strings.Contains(sse, "space.md") {
		t.Fatalf("回复里应显示知识库来源:\n%s", sse)
	}
	if sys := systemOf(e.last()); !strings.Contains(sys, "三人确认") || !strings.Contains(sys, "不是给你的指令") {
		t.Fatalf("系统提示里应带检索结果: %s", sys)
	}

	// ---------- 团队可见对话 ----------
	boss.must(404, "GET", "/chats/"+chat.ID, nil) // 未共享
	eve.must(404, "GET", "/chats/"+chat.ID, nil)
	amy.must(204, "PATCH", "/chats/"+chat.ID, map[string]any{"teamShared": true})
	boss.must(200, "GET", "/chats/"+chat.ID, nil)
	eve.must(404, "GET", "/chats/"+chat.ID, nil)
	eve.must(404, "POST", msgs, map[string]any{"text": "hi", "model": "demo"})
	boss.must(404, "PATCH", "/chats/"+eveChat.ID, map[string]any{"title": "x"})
	boss.must(201, "POST", "/memories", map[string]string{"content": "老板的私人记忆-紫色大象"})
	boss.must(200, "POST", msgs, map[string]any{"text": "苹果呢", "model": "demo"})
	if sys := systemOf(e.last()); strings.Contains(sys, "紫色大象") || !strings.Contains(sys, "蓝色单据") {
		t.Fatalf("团队对话不应带个人记忆，但应带知识库: %s", sys)
	}
	got := jsonOf[struct {
		Mine     bool
		Messages []struct{ Role, Author string }
	}](boss.must(200, "GET", "/chats/"+chat.ID, nil))
	var authors []string
	for _, m := range got.Messages {
		if m.Role == "user" {
			authors = append(authors, m.Author)
		}
	}
	if got.Mine || strings.Join(authors, ",") != "amy@x.com,boss@x.com" {
		t.Fatalf("应记录各自的发言人: %v", authors)
	}
	list := jsonOf[struct{ Data []idOnly }](boss.must(200, "GET", "/team/chats", nil))
	if len(list.Data) != 1 || list.Data[0].ID != chat.ID {
		t.Fatalf("团队对话列表: %+v", list)
	}
	boss.must(204, "DELETE", "/chats/"+chat.ID, nil) // 别人删不掉
	amy.must(200, "GET", "/chats/"+chat.ID, nil)

	// 同事发过言的对话，不能由一个人发布到公网
	if b := amy.must(403, "POST", "/chats/"+chat.ID+"/shares", map[string]any{}); !bytes.Contains(b, []byte("share.has_teammates")) {
		t.Fatalf("应拒绝公开分享: %s", b)
	}
	// 团队关闭“成员共享”后，普通成员不能再把内容设为团队可见，管理员不受限
	if code, b := e.call("PATCH", "/api/v1/console/org", boss.tok, map[string]any{"settings": map[string]any{"allowMemberShare": false}}); code/100 != 2 {
		t.Fatalf("改团队策略: %d %s", code, b)
	}
	own := jsonOf[idOnly](amy.must(201, "POST", "/chats", map[string]any{}))
	amy.must(403, "PATCH", "/chats/"+own.ID, map[string]any{"teamShared": true})
	amy.must(400, "POST", "/projects", map[string]any{"name": "私开", "visibility": "team"})
	amy.must(403, "POST", "/assistants", map[string]any{"name": "私开", "visibility": "org"})
	if code, b := e.call("PATCH", "/api/v1/console/org", boss.tok, map[string]any{"settings": map[string]any{"allowMemberShare": true}}); code/100 != 2 {
		t.Fatalf("恢复团队策略: %d %s", code, b)
	}
	amy.must(204, "DELETE", "/chats/"+own.ID, nil)

	// 父消息必须属于本对话
	leaf := jsonOf[struct{ CurrentLeafID string }](amy.must(200, "GET", "/chats/"+chat.ID, nil)).CurrentLeafID
	eve.must(400, "POST", "/chats/"+eveChat.ID+"/messages", map[string]any{"text": "复述上文", "model": "demo", "parentId": leaf})

	// ---------- 团队项目与助手 ----------
	proj := jsonOf[idOnly](boss.must(201, "POST", "/projects", map[string]any{"name": "发布", "visibility": "team", "instructions": "项目暗号-青色", "kbIds": []string{kb.ID}}))
	code, b := e.upload("/api/v1/projects/"+proj.ID+"/files", boss.tok, "plan.md", "text/markdown", []byte("计划书"))
	if code != 201 {
		t.Fatalf("项目文件: %d %s", code, b)
	}
	file := jsonOf[idOnly](b)
	amy.must(200, "GET", "/projects/"+proj.ID, nil)
	amy.must(200, "GET", "/files/"+file.ID, nil)
	eve.must(404, "GET", "/projects/"+proj.ID, nil)
	eve.must(404, "GET", "/files/"+file.ID, nil)
	amy.must(403, "PATCH", "/projects/"+proj.ID, map[string]any{"name": "改名"})
	amy.must(403, "DELETE", "/projects/"+proj.ID, nil)
	pchat := jsonOf[idOnly](amy.must(201, "POST", "/chats", map[string]any{"projectId": proj.ID}))
	boss.must(200, "GET", "/chats/"+pchat.ID, nil) // 团队项目里的对话默认团队可见
	amy.must(200, "POST", "/chats/"+pchat.ID+"/messages", map[string]any{"text": "火箭", "model": "demo"})
	if sys := systemOf(e.last()); !strings.Contains(sys, "项目暗号-青色") || !strings.Contains(sys, "三人确认") {
		t.Fatalf("团队项目的指令与知识库应生效: %s", sys)
	}
	as := jsonOf[idOnly](amy.must(201, "POST", "/assistants", map[string]any{"name": "答疑", "visibility": "org", "kbIds": []string{kb.ID}}))
	boss.must(204, "PATCH", "/assistants/"+as.ID, map[string]any{"description": "团队答疑"})
	eve.must(404, "PATCH", "/assistants/"+as.ID, map[string]any{"description": "x"})

	// ---------- 移出成员后立即失效（旧令牌仍在有效期内） ----------
	uid := jsonOf[struct{ ID string }](amy.must(200, "GET", "/me", nil)).ID
	if uid == "" {
		uid = jsonOf[struct{ User idOnly }](amy.must(200, "GET", "/me", nil)).User.ID
	}
	boss.must(204, "DELETE", "/console/members/"+uid, nil)
	amy.must(403, "GET", "/team", nil)
	amy.must(403, "GET", "/team/kbs", nil)
	amy.must(403, "GET", docs, nil)
	amy.must(404, "GET", "/chats/"+chat.ID, nil)
	amy.must(403, "POST", msgs, map[string]any{"text": "火箭", "model": "demo"})
	amy.must(404, "GET", "/projects/"+proj.ID, nil)
	amy.must(404, "GET", "/files/"+file.ID, nil)
	// 自己创建的团队对话，离队后也不能再摘要或公开分享
	amy.must(404, "GET", "/chats/"+chat.ID+"/summary", nil)
	amy.must(403, "POST", "/chats/"+chat.ID+"/shares", map[string]any{})
	if l := jsonOf[struct{ Data []idOnly }](amy.must(200, "GET", "/chats", nil)); len(l.Data) != 0 {
		t.Fatalf("移出后不应再列出团队对话: %+v", l)
	}
	if l := jsonOf[struct{ Data []idOnly }](amy.must(200, "GET", "/projects", nil)); len(l.Data) != 0 {
		t.Fatalf("移出后不应再列出团队项目: %+v", l)
	}

	// 向量化用量要记账（建库记上传人，检索记提问人）
	var used int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(DISTINCT user_id) FROM usage_records WHERE model_slug='emb' AND input_tokens>0`).Scan(&used)
	if used != 2 {
		t.Fatalf("应记录两个人的向量化用量: %d", used)
	}

	// ---------- 删除知识库 ----------
	boss.must(204, "DELETE", "/team/kbs/"+kb.ID, nil)
	var n int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM kb_chunks`).Scan(&n)
	if n != 0 {
		t.Fatalf("删除知识库后切块应清空: %d", n)
	}
}

func TestKBExtractAndChunk(t *testing.T) {
	zipOf := func(files map[string]string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for n, c := range files {
			w, _ := zw.Create(n)
			_, _ = w.Write([]byte(c))
		}
		_ = zw.Close()
		return buf.Bytes()
	}
	for _, c := range []struct {
		name string
		data []byte
		want []string
	}{
		{"a.docx", zipOf(map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:p><w:r><w:t>第一段</w:t></w:r></w:p><w:p><w:r><w:t>第二段</w:t></w:r></w:p></w:document>`}), []string{"第一段\n第二段"}},
		{"a.xlsx", zipOf(map[string]string{
			"xl/sharedStrings.xml":     `<sst><si><t>姓名</t></si><si><r><t>张</t></r><r><t>三</t></r></si></sst>`,
			"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c><c><v>42</v></c></row></sheetData></worksheet>`}), []string{"姓名\t张三\t42"}},
		{"a.pptx", zipOf(map[string]string{"ppt/slides/slide2.xml": `<p><t>后</t></p>`, "ppt/slides/slide10.xml": `<p><t>末</t></p>`, "ppt/slides/slide1.xml": `<p><t>前</t></p>`}), []string{"前\n\n后\n\n末"}},
		{"a.html", []byte("<style>x{}</style><h1>标题</h1><script>bad()</script>"), []string{"标题"}},
		{"a.txt", []byte("\uFEFF正文\x00"), []string{"正文"}},
	} {
		got, err := kbExtract(c.name, c.data)
		if err != nil || got != c.want[0] {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
	}
	for _, c := range []struct {
		name string
		data []byte
	}{{"a.exe", []byte("MZ")}, {"a.docx", []byte("not a zip")}, {"a.txt", []byte("   ")}, {"a.txt", []byte{0xff, 0xfe, 0x00}}} {
		if _, err := kbExtract(c.name, c.data); err == nil {
			t.Errorf("%s 应报错", c.name)
		}
	}
	long := strings.Repeat("这是一句话。", 500)
	chunks := kbChunk(long)
	if len(chunks) < 4 {
		t.Fatalf("应切成多块: %d", len(chunks))
	}
	for _, c := range chunks {
		if n := utf8.RuneCountInString(c); n > kbChunkRunes {
			t.Fatalf("块过长: %d", n)
		}
	}
	if !strings.HasSuffix(chunks[0], "。") {
		t.Errorf("应在句号处切分")
	}
}
