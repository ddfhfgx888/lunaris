package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestNormClientAndInfer(t *testing.T) {
	cases := map[string]string{"Lunaris-Android/1.4": "android", "windows": "windows", "Lunaris Desktop 2.0": "windows", "web": "web", "pi/1.5": "agent", "api": "api", "foo": "", "": ""}
	for in, want := range cases {
		if got := normClient(in); got != want {
			t.Fatalf("normClient(%q)=%q want %q", in, got, want)
		}
	}
	mk := func(h map[string]string) *http.Request {
		r, _ := http.NewRequest("GET", "/", nil)
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	ua := map[string]string{
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit Chrome/120 Electron/30.0": "windows",
		"okhttp/4.12.0": "android",
		"Mozilla/5.0 (Macintosh) Safari/605": "web",
		"curl/8.0": "unknown",
	}
	for u, want := range ua {
		if got := inferClient(mk(map[string]string{"User-Agent": u})); got != want {
			t.Fatalf("UA %q → %q want %q", u, got, want)
		}
	}
	// 自报优先于 Platform，Platform 优先于 UA
	if got := inferClient(mk(map[string]string{"X-Lunaris-Client": "Lunaris-Android", "X-Lunaris-Platform": "web", "User-Agent": "Mozilla/5.0"})); got != "android" {
		t.Fatal(got)
	}
	if got := inferClient(mk(map[string]string{"X-Lunaris-Platform": "windows", "User-Agent": "Mozilla/5.0"})); got != "windows" {
		t.Fatal(got)
	}
	if chatScene("code", "chat", false, false) != "code" || chatScene("chat", "thread", true, false) != "project_thread" ||
		chatScene("chat", "chat", true, false) != "background" || chatScene("chat", "chat", false, true) != "research" || chatScene("chat", "chat", false, false) != "chat" {
		t.Fatal("chatScene")
	}
}

// 对话：创建对话时记下 chats.client，发送消息时按本次请求头记 usage_records.client，场景 chat；超限拒绝写 ops_rejections。
func TestUsageClientScene(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := t.Context()
	// 以 Windows 客户端创建对话
	b, _ := json.Marshal(map[string]any{})
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/chats", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Lunaris-Platform", "windows")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var created struct{ ID string }
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	var cc string
	_ = e.s.DB.QueryRow(ctx, `SELECT COALESCE(client,'') FROM chats WHERE id=$1`, created.ID).Scan(&cc)
	if cc != "windows" {
		t.Fatalf("chats.client=%q", cc)
	}
	// 用 Android 客户端发消息：用量按本次请求记 android
	if c, out := e.sendWith(tok, created.ID, map[string]any{"text": "hi", "model": "demo"}, map[string]string{"X-Lunaris-Client": "Lunaris-Android/1.0"}); c != 200 {
		t.Fatalf("send %d %s", c, out)
	}
	var client, scene string
	if err := e.s.DB.QueryRow(ctx, `SELECT COALESCE(client,''), COALESCE(scene,'') FROM usage_records WHERE chat_id=$1 AND model_slug='demo' ORDER BY id DESC LIMIT 1`, created.ID).Scan(&client, &scene); err != nil {
		t.Fatal(err)
	}
	if client != "android" || scene != "chat" {
		t.Fatalf("usage client/scene = %s/%s", client, scene)
	}
	// 后台（没有请求上下文）：回退到对话的 client
	e.s.settleUp(ctx, "00000000-0000-0000-0000-000000000000", ruID(e, tok), created.ID, "demo", usageCounts{In: 1}, 0, 0, "done", upRef{Scene: "background"})
	_ = e.s.DB.QueryRow(ctx, `SELECT client, scene FROM usage_records WHERE chat_id=$1 ORDER BY id DESC LIMIT 1`, created.ID).Scan(&client, &scene)
	if client != "windows" || scene != "background" {
		t.Fatalf("后台用量应回退到对话的 client: %s/%s", client, scene)
	}
	// 没有任何来源：unknown
	e.s.settleUp(ctx, "00000000-0000-0000-0000-000000000000", ruID(e, tok), "", "demo", usageCounts{In: 1}, 0, 0, "done", upRef{})
	_ = e.s.DB.QueryRow(ctx, `SELECT client, scene FROM usage_records ORDER BY id DESC LIMIT 1`).Scan(&client, &scene)
	if client != "unknown" || scene != "chat" {
		t.Fatalf("无来源: %s/%s", client, scene)
	}
	// 超限拒绝记录
	e.s.recordRejection(ctx, ruID(e, tok), "demo", "chat", "web", "plan.limit_window")
	e.s.recordRejection(ctx, ruID(e, tok), "demo", "chat", "web", "chat.not_found") // 非超限不记
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM ops_rejections`).Scan(&n)
	if n != 1 {
		t.Fatalf("ops_rejections=%d", n)
	}
}
