package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// 渠道密钥失效（401 / 403）时换到备用渠道。
func TestFailoverOnBadChannelKey(t *testing.T) {
	for _, st := range []int{401, 403} {
		e := newREnv(t)
		bad, good := errUp(t, st), okUp(t, "from-good")
		a, b := e.channel(t, "bad", bad.srv.URL), e.channel(t, "good", good.srv.URL)
		mid := e.model(t, "m1", a, nil)
		e.routes(t, mid,
			map[string]any{"channelId": a, "upstreamName": "x", "priority": 9},
			map[string]any{"channelId": b, "upstreamName": "y", "priority": 1})
		if code, out := e.send("m1", nil); code != 200 || !strings.Contains(out, "from-good") || strings.Contains(out, "event: error") {
			t.Errorf("%d 应换到备用渠道：%d %s", st, code, out)
		}
		routeBreaker.reset()
	}
}

// 用过工具后，最后一轮没有用量（被中断）时也要计入这一轮。
func TestLastRoundWithoutUsageIsCounted(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, _ *http.Request, body map[string]any) bool {
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		w.Header().Set("Content-Type", "text/event-stream")
		if last["role"] == "tool" {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", strings.Repeat("a", 400))
			return true
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"memory_save","arguments":"{\"content\":\"x\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":50}}`+"\n\ndata: [DONE]\n\n")
		return true
	}
	e.mu.Unlock()
	chat := newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "记一下", "model": "demo"}, nil)
	var in, out int
	if err := e.s.DB.QueryRow(context.Background(), `SELECT input_tokens, output_tokens FROM usage_records WHERE chat_id=$1`, chat).Scan(&in, &out); err != nil {
		t.Fatal(err)
	}
	if out != 150 || in <= 1000 {
		t.Errorf("输入 %d 输出 %d，输出应为 50+100", in, out)
	}
}

// 离开团队后，个人数据导出不再包含团队空间里的项目和对话。
func TestExportSkipsFormerTeams(t *testing.T) {
	e, _, admin := m5Setup(t)
	bob := extUser(t, e, admin, "b@x.com")
	chat := newChat5(e, bob)
	e.call("POST", api5+"/projects", bob, map[string]any{"name": "团队机密项目"})
	names := func() string {
		_, zb := e.call("GET", api5+"/me/export", bob, nil)
		zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		for _, f := range zr.File {
			rc, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(rc)
			_ = rc.Close()
			sb.WriteString(f.Name + b.String())
		}
		return sb.String()
	}
	if s := names(); !strings.Contains(s, chat) || !strings.Contains(s, "团队机密项目") {
		t.Fatal("在团队里时应能导出")
	}
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE org_members SET status='disabled' WHERE user_id=(SELECT id FROM users WHERE email='b@x.com')`); err != nil {
		t.Fatal(err)
	}
	if s := names(); strings.Contains(s, chat) || strings.Contains(s, "团队机密项目") {
		t.Error("离开后不应再导出团队内容")
	}
}

// 较长的中文作品可以分享，内容完整。
func TestShareLongChineseArtifact(t *testing.T) {
	e, _, admin := m5Setup(t)
	extMember(t, e, admin, "b@x.com")
	chat := newChat5(e, admin)
	long := "x" + strings.Repeat("汉", 30000) + "结尾"
	extInsertAssistant(t, e, chat, `<artifact identifier="page" type="html" title="长文">`+long+`</artifact>`)
	if c, b := e.call("POST", api5+"/artifacts/"+chat+"/page/share", admin, map[string]string{"email": "b@x.com"}); c != 201 {
		t.Fatalf("分享：%d %s", c, b)
	}
	var got string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT content FROM shared_artifacts LIMIT 1`).Scan(&got)
	if got != long {
		t.Errorf("内容不完整：%d / %d 字节", len(got), len(long))
	}
	if s := cutBytes("汉字", 4); s != "汉" || !utf8.ValidString(s) {
		t.Errorf("%q", s)
	}
}

// 编辑团队插件时没有重新填写认证头，原来的要保留；换了地址则不带过去。
func TestPluginEditKeepsHeaders(t *testing.T) {
	e, _, admin := m5Setup(t)
	server := func(url string) map[string]any {
		return map[string]any{"name": "套件", "mcpServers": []map[string]any{{"name": "alpha", "url": url}}}
	}
	def := server("http://127.0.0.1:1/mcp")
	def["mcpServers"].([]map[string]any)[0]["headers"] = map[string]string{"Authorization": "Bearer s"}
	c, b := e.call("POST", api5+"/console/plugins", admin, def)
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	id := jsonOf[struct{ ID string }](b).ID
	kept := func() bool {
		p, err := scanPlugin(e.s.DB.QueryRow(context.Background(), `SELECT `+pluginCols+` FROM plugins WHERE id::text=$1`, id))
		if err != nil {
			t.Fatal(err)
		}
		return p.Servers[0].HeadersEnc != ""
	}
	if c, b := e.call("PUT", api5+"/console/plugins/"+id, admin, server("http://127.0.0.1:1/mcp")); c >= 300 || !kept() {
		t.Errorf("应保留认证头：%d %s", c, b)
	}
	if c, b := e.call("PUT", api5+"/console/plugins/"+id, admin, server("http://127.0.0.1:2/mcp")); c >= 300 || kept() {
		t.Errorf("换地址不应带上旧认证头：%d %s", c, b)
	}
}

// 仓库地址里不能带用户名或令牌。
func TestRepoURLRejectsCredentials(t *testing.T) {
	e, _, tok := m5Setup(t)
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "repo": "https://me:tok@github.com/a/b.git"}}); c != 400 {
		t.Errorf("%d %s", c, b)
	}
}

// 限频表会清掉过期的键。
func TestRateTablesAreSwept(t *testing.T) {
	f, l := newFailTracker(5, time.Minute), newRateLimiter()
	old := time.Now().Add(-time.Hour)
	for i := range 1500 {
		f.m[fmt.Sprint(i)], l.m[fmt.Sprint(i)] = []time.Time{old}, []time.Time{old}
	}
	f.fail("a")
	l.allow("a", 10)
	if len(f.m) != 1 || len(l.m) != 1 {
		t.Errorf("没有清理：%d %d", len(f.m), len(l.m))
	}
}
