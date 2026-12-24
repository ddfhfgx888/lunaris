package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 抓取的网页里有大量 <style>/<script> 时，解析时间随大小线性增长。
func TestHTMLToTextIsLinear(t *testing.T) {
	src := strings.Repeat("<style>a</STYLE><script>if(a</b){}</script >", 45000) + "<p>正文</p><style>没有结束"
	start := time.Now()
	_, text := htmlToText(src)
	if d := time.Since(start); d > 3*time.Second { // 原来约需几分钟
		t.Fatalf("%d KB 用了 %v", len(src)>>10, d)
	}
	if text != "正文" {
		t.Fatalf("正文 %q", trunc(text, 100))
	}
}

// 不能把别人对话里的消息接进自己的上下文。
func TestCrossChatHistoryIsRefused(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	newChat := func() string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	}
	victim, mine := newChat(), newChat()
	add := func(chat string, parent any, role, text string) (id string) {
		t.Helper()
		if err := e.s.DB.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,status) VALUES ($1,$2,$3,jsonb_build_object('text',$4::text),'done') RETURNING id`, chat, parent, role, text).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	secret := add(victim, nil, "user", "别人的秘密")
	own := add(mine, nil, "user", "我的消息")
	if c, b := e.call("PATCH", api5+"/chats/"+mine, tok, map[string]any{"currentLeafId": secret}); c != 400 {
		t.Errorf("把别的对话的消息设为当前叶子：%d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/chats/"+mine, tok, map[string]any{"currentLeafId": strings.ToUpper(own)}); c != 204 {
		t.Errorf("自己对话里的消息应该可以：%d %s", c, b)
	}
	// 库里已经有这样的记录时，历史也不会越过对话
	leaf := add(mine, secret, "user", "继续")
	h, err := e.s.history(ctx, leaf)
	if err != nil || len(h) != 1 {
		t.Fatalf("历史 %v %+v", err, h)
	}
	// 生成图片追加消息时不接到别的对话后面
	if _, err := e.s.DB.Exec(ctx, `UPDATE chats SET current_leaf_id=$2 WHERE id=$1`, mine, secret); err != nil {
		t.Fatal(err)
	}
	if h, _ := e.s.history(ctx, add(mine, own, "assistant", "好")); len(h) != 2 {
		t.Fatalf("同一对话内的历史应完整：%+v", h)
	}
}

// 长时间运行的编码会话不会被当成闲置沙箱休眠。
func TestRunningSandboxIsKeptAwake(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
	var node, box string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO sandbox_nodes (name,endpoint,token_enc,max_sandboxes) VALUES ('n','http://127.0.0.1:1','x',5) RETURNING id`).Scan(&node); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO sandboxes (org_id,user_id,node_id,mem_mb,status,last_used_at) SELECT org_id,$1,$2,512,'running',now()-interval '20 minutes' FROM org_members WHERE user_id=$1 LIMIT 1 RETURNING id`, uid, node).Scan(&box); err != nil {
		t.Fatal(err)
	}
	old := sandboxKeepEvery
	sandboxKeepEvery = 20 * time.Millisecond
	defer func() { sandboxKeepEvery = old }()
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { e.s.keepSandboxAwake(run, box); close(done) }()
	time.Sleep(300 * time.Millisecond)
	stop()
	<-done
	e.s.sweepSandboxes(ctx)
	var status string
	_ = e.s.DB.QueryRow(ctx, `SELECT status FROM sandboxes WHERE id=$1`, box).Scan(&status)
	if status != "running" {
		t.Fatalf("运行中的沙箱被改成 %q", status)
	}
}
