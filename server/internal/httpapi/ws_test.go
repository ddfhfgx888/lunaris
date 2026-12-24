package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDesktopWebSocket(t *testing.T) {
	e, upstream := newEnv(t)
	api := "/api/v1"
	code, b := e.call("POST", api+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/platform/channels", tok, map[string]any{"name": "t", "baseUrl": upstream, "keys": []string{"sk"}})))
	e.call("POST", api+"/platform/models", tok, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})
	chat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/chats", tok, map[string]any{}))).ID

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + api + "/ws"

	// 无令牌被拒绝
	if _, resp, err := websocket.Dial(ctx, wsURL, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("无令牌应 401: %v %v", err, resp)
	}
	c, _, err := websocket.Dial(ctx, wsURL+"?device=my-pc", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	read := func() wsMsg {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("读取: %v", err)
		}
		var m wsMsg
		_ = json.Unmarshal(data, &m)
		return m
	}
	send := func(m wsMsg) { d, _ := json.Marshal(m); _ = c.Write(ctx, websocket.MessageText, d) }
	hello := read()
	if hello.Type != "hello" || hello.Device == "" {
		t.Fatalf("应先收到 hello: %+v", hello)
	}
	dev := hello.Device // 旧客户端（proto=1）：聊天请求带自己的 deviceId 才算本机自用

	// 不带 deviceId 的 desktop:true 无法证明来自本机：403
	if c, b := e.call("POST", api+"/chats/"+chat+"/messages", tok, map[string]any{"text": "hello", "model": "demo", "desktop": true}); c != 403 || errCode(b) != "remote.not_allowed" {
		t.Fatalf("无本机证明应 403 remote.not_allowed: %d %s", c, b)
	}

	// 未注册工具时：请求 desktop 不提供本机工具
	e.streamChat(tok, chat, map[string]any{"text": "hello", "model": "demo", "desktop": true, "deviceId": dev}, nil)
	if contains(toolNames(e.last()), "local__fs_read") {
		t.Fatal("未注册工具时不应提供本机工具")
	}

	send(wsMsg{Type: "tools.register", Tools: []wsTool{
		{Name: "fs_read", Description: "读取文件", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
		{Name: "bad name!", Description: "非法名称"},
	}})
	if m := read(); m.Type != "tools.registered" || m.Output != "1" {
		t.Fatalf("应只接受合法名称的工具: %+v", m)
	}
	if lb := string(mustBody(e.call("GET", api+"/desktop/devices", tok, nil))); !strings.Contains(lb, `"fs_read"`) || strings.Contains(lb, dev) || !strings.Contains(lb, `"legacy":true`) {
		t.Fatalf("设备列表应包含已注册的工具、标记旧客户端且不暴露旧客户端的真实 id: %s", lb)
	}

	// 桌面端处理工具调用
	done := make(chan string, 1)
	go func() {
		m := read()
		if m.Type != "tool.call" || m.Tool != "fs_read" || !strings.Contains(string(m.Args), "C:/a.txt") {
			done <- "收到的调用不对: " + m.Type + " " + m.Tool + " " + string(m.Args)
			return
		}
		send(wsMsg{Type: "tool.result", ID: m.ID, OK: true, Output: "文件内容 ABC"})
		done <- ""
	}()
	s := e.streamChat(tok, chat, map[string]any{"text": "use desktop", "model": "demo", "desktop": true, "deviceId": dev}, nil)
	if msg := <-done; msg != "" {
		t.Fatal(msg)
	}
	if !strings.Contains(s, "TOOLRESULT:文件内容 ABC") {
		t.Fatalf("工具结果应回到模型:\n%s", s)
	}

	// 桌面端报告失败
	go func() {
		m := read()
		send(wsMsg{Type: "tool.result", ID: m.ID, OK: false, Error: "用户在本机拒绝了"})
	}()
	s = e.streamChat(tok, chat, map[string]any{"text": "use desktop", "model": "demo", "desktop": true, "deviceId": dev}, nil)
	if !strings.Contains(s, "用户在本机拒绝了") {
		t.Fatalf("失败应回传:\n%s", s)
	}

	// 断开后设备消失，不再提供工具
	c.Close(websocket.StatusNormalClosure, "bye")
	time.Sleep(300 * time.Millisecond)
	e.streamChat(tok, chat, map[string]any{"text": "hello", "model": "demo", "desktop": true, "deviceId": dev}, nil)
	if contains(toolNames(e.last()), "local__fs_read") {
		t.Fatal("断开后不应再提供本机工具")
	}
}
