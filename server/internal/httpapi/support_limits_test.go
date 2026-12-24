package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type supportReply struct {
	Ticket struct {
		ID, HandlerMode, Status string
	}
	GuestToken string
	Messages   []struct{ SenderType, Content string }
}

func guestPost(e *env, path, guestTok string, body any) (int, supportReply) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/support/guest/tickets"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Guest-Token", guestTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Error(err)
		return 0, supportReply{}
	}
	defer resp.Body.Close()
	var v supportReply
	_ = json.NewDecoder(resp.Body).Decode(&v)
	return resp.StatusCode, v
}

func supportSetup(t *testing.T, set map[string]any) (e *env, tok string, calls *atomic.Int32) {
	e, _, tok = m5Setup(t)
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE models SET price_input_per_m=100, price_output_per_m=100`); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"enabled": true, "guestEnabled": true, "aiEnabled": true, "aiModel": "demo"}
	for k, v := range set {
		cfg[k] = v
	}
	if c, b := e.call("PUT", api5+"/platform/support/settings", tok, cfg); c != 200 {
		t.Fatalf("客服设置: %d %s", c, b)
	}
	calls = &atomic.Int32{}
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool { calls.Add(1); return false }
	e.mu.Unlock()
	return e, tok, calls
}

func supportUsage(t *testing.T, e *env, guest bool) (rows, tokens, cost int64) {
	t.Helper()
	if err := e.s.DB.QueryRow(context.Background(), `SELECT count(*), COALESCE(sum(input_tokens+output_tokens),0)::bigint, COALESCE(sum(cost_micro),0)::bigint
		FROM support_ai_usage WHERE guest=$1 AND status='done'`, guest).Scan(&rows, &tokens, &cost); err != nil {
		t.Fatal(err)
	}
	return
}

// 访客：并发发消息也不能超过每日次数；用完转人工；每次回复都有用量与费用；登录用户不受访客影响。
func TestSupportAIDailyLimitUnderConcurrency(t *testing.T) {
	e, tok, calls := supportSetup(t, map[string]any{"aiDailyPerVisitor": 3})
	code, first := guestPost(e, "", "", map[string]any{"message": "hello"})
	if code != 201 || first.Ticket.HandlerMode != "ai" {
		t.Fatalf("建工单: %d %+v", code, first)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			guestPost(e, "/"+first.Ticket.ID+"/messages", first.GuestToken, map[string]any{"content": "还有一个问题"})
		}()
	}
	wg.Wait()
	if n := calls.Load(); n != 3 {
		t.Errorf("上游被调用 %d 次，应为 3", n)
	}
	rows, tokens, cost := supportUsage(t, e, true)
	if rows != 3 || tokens == 0 || cost != tokens*100 {
		t.Errorf("用量记录 %d 条、%d tokens、费用 %d；应为 3 条且费用 = tokens × 100", rows, tokens, cost)
	}
	_, last := guestPost(e, "/"+first.Ticket.ID+"/messages", first.GuestToken, map[string]any{"content": "在吗"})
	if last.Ticket.HandlerMode != "human" || last.Ticket.Status != "waiting_human" {
		t.Errorf("限额用完应转人工: %+v", last.Ticket)
	}
	// 换一个工单也不行：按 IP 计
	if _, v := guestPost(e, "", "", map[string]any{"message": "hello again"}); v.Ticket.HandlerMode != "human" {
		t.Errorf("新工单绕过了每日上限: %+v", v.Ticket)
	}
	if c, b := e.call("POST", api5+"/support/tickets", tok, map[string]any{"message": "hello"}); c != 201 || jsonOf[supportReply](b).Ticket.HandlerMode != "ai" {
		t.Errorf("登录用户不应受访客限额影响: %d %s", c, b)
	}
	if rows, _, cost := supportUsage(t, e, false); rows != 1 || cost == 0 {
		t.Errorf("登录用户的客服回复没有记账: %d 条 费用 %d", rows, cost)
	}
	if n := calls.Load(); n != 4 {
		t.Errorf("上游共被调用 %d 次，应为 4", n)
	}
}

func TestSupportAIBudgetAndGuestSwitch(t *testing.T) {
	e, tok, calls := supportSetup(t, map[string]any{"aiDailyBudget": 0.0001})
	for i, want := range []string{"ai", "human"} { // 第一次的花费已超过预算，第二次不再调用
		if _, v := guestPost(e, "", "", map[string]any{"message": "hello"}); v.Ticket.HandlerMode != want {
			t.Errorf("第 %d 次: %+v，应为 %s", i+1, v.Ticket, want)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("上游被调用 %d 次，应为 1", n)
	}
	// 旧版页面保存时不带新字段：不改动限额；关闭访客 AI 后不调用上游
	e.call("PUT", api5+"/platform/support/settings", tok, map[string]any{"enabled": true, "guestEnabled": true, "aiEnabled": true})
	if cfg := e.s.supportCfg(context.Background()); cfg.AIDailyBudget != 0.0001 || cfg.AIDailyPerVisitor != supportAIPerVisitorDefault || !cfg.aiFor(true) {
		t.Errorf("限额被旧请求改掉: %+v", cfg)
	}
	e.call("PUT", api5+"/platform/support/settings", tok, map[string]any{"enabled": true, "guestEnabled": true, "aiEnabled": true, "guestAiEnabled": false, "aiDailyBudget": 100})
	if _, v := guestPost(e, "", "", map[string]any{"message": "hello"}); v.Ticket.HandlerMode != "human" || calls.Load() != 1 {
		t.Errorf("访客 AI 已关闭仍在回复: %+v 调用 %d", v.Ticket, calls.Load())
	}
}

// 访客中途关掉页面：回复与用量照常落库。
func TestSupportAIRecordedAfterDisconnect(t *testing.T) {
	e, _, _ := supportSetup(t, nil)
	started := make(chan struct{}, 1)
	e.mu.Lock()
	e.hook = func(http.ResponseWriter, *http.Request, map[string]any) bool {
		started <- struct{}{}
		time.Sleep(300 * time.Millisecond)
		return false
	}
	e.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+api5+"/support/guest/tickets", bytes.NewReader([]byte(`{"message":"hello"}`)))
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("请求应已被取消")
	}
	for range 50 {
		if rows, _, cost := supportUsage(t, e, true); rows == 1 && cost > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("断开后没有用量记录")
}

func TestSupportMessageRate(t *testing.T) {
	e, _, _ := supportSetup(t, map[string]any{"guestAiEnabled": false})
	_, v := guestPost(e, "", "", map[string]any{"message": "hello"})
	limited := 0
	for range supportMsgPerMin + 5 {
		if c, _ := guestPost(e, "/"+v.Ticket.ID+"/messages", v.GuestToken, map[string]any{"content": "x"}); c == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 5 {
		t.Errorf("被限频 %d 次，应为 5", limited)
	}
}

func TestSupportGuestVisitorKey(t *testing.T) {
	key := func(addr string) string {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = addr
		return supportGuestVisitor(r).Key
	}
	if key("[2001:db8:1:2::1]:1") != key("[2001:db8:1:2:ffff::9]:2") {
		t.Error("同一 IPv6 /64 应算同一访客")
	}
	if key("[2001:db8:1:2::1]:1") == key("[2001:db8:1:3::1]:1") || key("1.2.3.4:1") == key("1.2.3.5:1") {
		t.Error("不同网络不应算同一访客")
	}
	if key("1.2.3.4:1") != key("[::ffff:1.2.3.4]:9") {
		t.Error("IPv4 映射地址应与 IPv4 相同")
	}
}
