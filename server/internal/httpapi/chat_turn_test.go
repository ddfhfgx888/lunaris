package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 同一个对话里几条消息同时发出、又以相反的顺序结束：都必须留在同一条线上，不能变成互相遮住的版本。
func TestConcurrentMessagesStayOnOneLine(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	const n = 4
	var arrived atomic.Int32
	all := make(chan struct{})
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		text := fmt.Sprint(body["messages"])
		if !strings.Contains(text, "同时发言") {
			return false
		}
		if arrived.Add(1) == n {
			close(all)
		}
		select {
		case <-all:
		case <-time.After(20 * time.Second):
		}
		// 先开始的后结束
		time.Sleep(time.Duration(n-int(arrived.Load())%n) * 60 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
		return true
	}
	e.mu.Unlock()
	chat := jsonOf[idOnly](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, map[string]any{"text": fmt.Sprintf("同时发言 %d", i), "model": "demo"}); code != 200 {
				t.Errorf("第 %d 条：%d %s", i, code, b)
			}
		}()
	}
	wg.Wait()

	var forks, visible int
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM messages WHERE chat_id=$1 GROUP BY parent_id HAVING count(*)>1) x`, chat).Scan(&forks); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DB.QueryRow(ctx, `WITH RECURSIVE p AS (
		SELECT m.id, m.parent_id, m.role FROM messages m JOIN chats c ON c.current_leaf_id=m.id WHERE c.id=$1
		UNION ALL SELECT m.id, m.parent_id, m.role FROM messages m JOIN p ON m.id=p.parent_id) SELECT count(*) FROM p WHERE role='user'`, chat).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if forks != 0 || visible != n {
		t.Errorf("分叉 %d 处（应为 0），当前这条线上有 %d 条用户消息（应为 %d）", forks, visible, n)
	}
}

// 编辑仍然产生新版本；生成期间改的标题不被覆盖。
func TestEditStillBranchesAndKeepsRename(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	chat := jsonOf[idOnly](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		_, _ = e.s.DB.Exec(ctx, `UPDATE chats SET title='我起的名字' WHERE id=$1`, chat)
		return false
	}
	e.mu.Unlock()
	send := func(body map[string]any) {
		t.Helper()
		body["model"] = "demo"
		if code, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, body); code != 200 {
			t.Fatalf("%d %s", code, b)
		}
	}
	send(map[string]any{"text": "第一版"})
	send(map[string]any{"text": "第二版", "root": true})
	var roots int
	var title, last string
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM messages WHERE chat_id=$1 AND parent_id IS NULL`, chat).Scan(&roots)
	_ = e.s.DB.QueryRow(ctx, `SELECT c.title, u.content->>'text' FROM chats c JOIN messages a ON a.id=c.current_leaf_id JOIN messages u ON u.id=a.parent_id WHERE c.id=$1`, chat).Scan(&title, &last)
	if roots != 2 || title != "我起的名字" || last != "第二版" {
		t.Errorf("根消息 %d 条，标题 %q，当前版本 %q", roots, title, last)
	}
}

// 上游把向量维度改了而模型名没变：不能假装“没有相关内容”，要标出需要重新处理的文档，重新处理后恢复。
func TestKnowledgeDimensionChange(t *testing.T) {
	e, up := newEnv(t)
	var dim atomic.Int32
	dim.Store(2)
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		if !strings.HasSuffix(r.URL.Path, "/embeddings") {
			return false
		}
		var data []map[string]any
		for i := range body["input"].([]any) {
			v := make([]float64, dim.Load())
			for k := range v {
				v[k] = 1
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		writeJSON(w, 200, map[string]any{"data": data, "usage": map[string]any{"prompt_tokens": 5}})
		return true
	}
	user := func(email string) *teamUser {
		tp := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1"})))
		return &teamUser{t: t, e: e, email: email, tok: tp.AccessToken, refresh: tp.RefreshToken}
	}
	root, amy := user("root@x.com"), user("amy@x.com")
	ch := jsonOf[idOnly](root.must(201, "POST", "/platform/channels", map[string]any{"name": "c", "baseUrl": up, "keys": []string{"sk-test"}}))
	root.must(201, "POST", "/platform/models", map[string]any{"slug": "emb", "channelId": ch.ID, "upstreamName": "e", "capabilities": []string{"embedding"}})
	team := jsonOf[idOnly](root.must(201, "POST", "/orgs", map[string]string{"name": "研发"}))
	root.switchOrg(team.ID)
	e.giveTeam(t, team.ID, 10, 30)
	kb := jsonOf[idOnly](root.must(201, "POST", "/team/kbs", map[string]string{"name": "手册"})).ID
	code, b := e.upload(api5+"/team/kbs/"+kb+"/documents", root.tok, "a.md", "text/markdown", []byte("报销流程"))
	if code != 201 {
		t.Fatalf("%d %s", code, b)
	}
	doc := jsonOf[idOnly](b).ID
	root.waitDoc(kb, doc)
	stale := func() bool {
		return jsonOf[struct{ Data []struct{ Stale bool } }](root.must(200, "GET", "/team/kbs/"+kb+"/documents", nil)).Data[0].Stale
	}
	search := map[string]string{"query": "报销"}
	root.must(200, "POST", "/team/kbs/"+kb+"/search", search)
	if stale() {
		t.Error("维度没变，不应标记过期")
	}
	dim.Store(3)
	if b := root.must(502, "POST", "/team/kbs/"+kb+"/search", search); !strings.Contains(string(b), "重新处理") {
		t.Errorf("应提示重新处理：%s", b)
	}
	if !stale() {
		t.Error("维度变了，文档应标记为需要重新处理")
	}
	root.must(204, "POST", "/team/kbs/"+kb+"/documents/"+doc+"/reprocess", nil)
	root.waitDoc(kb, doc)
	if hits := jsonOf[struct{ Data []kbHit }](root.must(200, "POST", "/team/kbs/"+kb+"/search", search)); len(hits.Data) != 1 || stale() {
		t.Errorf("重新处理后应恢复：%+v", hits)
	}

	// 被移出团队后，旧令牌不能再在原团队里新建对话
	inv := jsonOf[struct{ Token string }](root.must(201, "POST", "/console/invitations", map[string]any{}))
	amy.must(200, "POST", "/invitations/accept", map[string]string{"token": inv.Token})
	amy.switchOrg(team.ID)
	amy.must(201, "POST", "/chats", map[string]any{})
	if _, err := e.s.DB.Exec(context.Background(), `DELETE FROM org_members WHERE org_id=$1 AND user_id=(SELECT id FROM users WHERE email='amy@x.com')`, team.ID); err != nil {
		t.Fatal(err)
	}
	amy.must(403, "POST", "/chats", map[string]any{})
}
