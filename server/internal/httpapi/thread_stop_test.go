package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// 运行中的子线程可以停止；删除子线程、删除项目都会中止它正在进行的模型请求（否则会继续跑完并计费）。
func TestStopAndDeleteRunningThread(t *testing.T) {
	e, _, tok := m5Setup(t)
	started, aborted := make(chan struct{}, 4), make(chan struct{}, 4)
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		if !contains(toolNames(body), "request_decision") { // 只拦子线程的请求
			return false
		}
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			aborted <- struct{}{}
		case <-time.After(20 * time.Second):
		}
		return true
	}
	e.mu.Unlock()
	wait := func(what string, ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("没有等到：%s", what)
		}
	}
	spawn := func() (pid, tid string) {
		t.Helper()
		pid, mainID := e.newProject(t, tok, map[string]any{"name": "站点"})
		e.streamChat(tok, mainID, map[string]any{"text": "spawnit", "model": "demo"}, nil)
		wait("子线程开始请求模型", started)
		return pid, e.threads(t, tok, pid)[0].ID
	}

	pid, tid := spawn()
	if c, b := e.call("POST", api5+"/chats/"+tid+"/stop", tok, nil); c != 204 {
		t.Fatalf("停止：%d %s", c, b)
	}
	wait("停止后模型请求中止", aborted)
	waitFor(t, "子线程回到空闲", func() bool { return e.threadByID(t, tok, pid, tid).Status == "idle" })
	if c, b := e.call("POST", api5+"/chats/"+tid+"/stop", tok, nil); c != 409 || errCode(b) != "thread.not_running" {
		t.Errorf("没有在运行：%d %s", c, b)
	}
	other := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	if c, b := e.call("POST", api5+"/chats/"+other+"/stop", tok, nil); c != 400 || errCode(b) != "chat.not_thread" {
		t.Errorf("普通对话：%d %s", c, b)
	}

	_, tid = spawn()
	if c, _ := e.call("DELETE", api5+"/chats/"+tid, tok, nil); c != 204 {
		t.Fatal(c)
	}
	wait("删除子线程后模型请求中止", aborted)

	pid, _ = spawn()
	if c, _ := e.call("DELETE", api5+"/projects/"+pid, tok, nil); c != 204 {
		t.Fatal(c)
	}
	wait("删除项目后模型请求中止", aborted)
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM projects WHERE id=$1`, pid).Scan(&n)
	if n != 0 {
		t.Error("项目没有删除")
	}
}
