package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// 进程不在了的回答标记为失败；仍有进程在生成的、别的后端实例正在生成的都不能动。
func TestInterruptedRepliesAreClosed(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	chat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{})))
	const other, dead = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	e.s.instanceBeat(ctx)
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO server_instances (id,seen_at) VALUES ($1,now()),($2,now()-interval '10 minutes') ON CONFLICT (id) DO UPDATE SET seen_at=excluded.seen_at`, other, dead); err != nil {
		t.Fatal(err)
	}
	add := func(owner any, age, status string) (id string) {
		t.Helper()
		if err := e.s.DB.QueryRow(ctx, `INSERT INTO messages (chat_id,role,content,status,gen_instance,created_at) VALUES ($1,'assistant','{"text":"写到一半"}',$2,$3,now()-$4::interval) RETURNING id`,
			chat.ID, status, owner, age).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	cases := []struct{ name, id, want string }{
		{"本进程正在生成", add(e.s.instanceID, "5 minutes", "streaming"), "streaming"},
		{"别的实例正在生成", add(other, "2 hours", "streaming"), "streaming"},
		{"进程已不在", add(dead, "1 minute", "streaming"), "error"},
		{"进程已正常退出（没有登记）", add("33333333-3333-4333-8333-333333333333", "1 second", "streaming"), "error"},
		{"升级前开始、可能还在生成", add(nil, "5 minutes", "streaming"), "streaming"},
		{"升级前遗留", add(nil, "2 hours", "streaming"), "error"},
		{"早已完成", add(dead, "2 hours", "done"), "done"},
	}
	if n := e.s.failInterruptedReplies(ctx); n != 3 {
		t.Errorf("处理了 %d 条，应为 3", n)
	}
	for _, c := range cases {
		var status, text, errText string
		if err := e.s.DB.QueryRow(ctx, `SELECT status, content->>'text', COALESCE(content->>'error','') FROM messages WHERE id=$1`, c.id).Scan(&status, &text, &errText); err != nil {
			t.Fatal(err)
		}
		if status != c.want || text != "写到一半" || (status == "error") != (errText == interruptedText) {
			t.Errorf("%s：状态 %q（应为 %q），正文 %q，错误 %q", c.name, status, c.want, text, errText)
		}
	}
}

// 重启收尾不影响别的实例正在运行的子线程。
func TestInterruptedThreadsKeepOtherInstances(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	thread := func(owner string) (id string) {
		t.Helper()
		id = jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
		if _, err := e.s.DB.Exec(ctx, `UPDATE chats SET kind='thread', thread_status='running' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.s.DB.Exec(ctx, `INSERT INTO messages (chat_id,role,content,status,gen_instance) VALUES ($1,'assistant','{"text":""}','streaming',$2)`, id, owner); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const other, dead = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO server_instances (id) VALUES ($1) ON CONFLICT (id) DO UPDATE SET seen_at=now()`, other); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{thread(other): "running", thread(dead): "idle"}
	e.s.failInterruptedThreads(ctx)
	for id, w := range want {
		var got string
		_ = e.s.DB.QueryRow(ctx, `SELECT thread_status FROM chats WHERE id=$1`, id).Scan(&got)
		if got != w {
			t.Errorf("子线程状态 %q，应为 %q", got, w)
		}
	}
}

// 用户点停止：无论停在输出前还是输出中，都记为“已停止”，不是模型服务出错，也不写进后台的上游错误记录。
func TestStopIsNotAnUpstreamError(t *testing.T) {
	for _, first := range []string{"", "写到一半"} {
		t.Run(fmt.Sprintf("已输出=%q", first), func(t *testing.T) {
			e, _, tok := m5Setup(t)
			started := make(chan struct{}, 1)
			e.mu.Lock()
			e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
				w.Header().Set("Content-Type", "text/event-stream")
				if first != "" {
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", first)
				}
				w.(http.Flusher).Flush()
				started <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
				return true
			}
			e.mu.Unlock()
			chat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{})))
			bb, _ := json.Marshal(map[string]any{"text": "你好", "model": "demo"})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+api5+"/chats/"+chat.ID+"/messages", bytes.NewReader(bb))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			<-started
			time.Sleep(200 * time.Millisecond)
			cancel()

			var status, text, errText string
			for i := 0; i < 100; i++ {
				_ = e.s.DB.QueryRow(context.Background(), `SELECT status, content->>'text', COALESCE(content->>'error','') FROM messages WHERE chat_id=$1 AND role='assistant'`, chat.ID).Scan(&status, &text, &errText)
				if status != "streaming" && status != "" {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if status != "stopped" || errText != "" || text != first {
				t.Errorf("状态 %q，正文 %q，错误 %q", status, text, errText)
			}
			var n int
			_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='chat.upstream_error'`).Scan(&n)
			if n != 0 {
				t.Errorf("记了 %d 条上游错误", n)
			}
		})
	}
}
