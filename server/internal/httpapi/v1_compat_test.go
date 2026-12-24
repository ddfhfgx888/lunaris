package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// /v1 网关加固（api/CHANGES.md §65）：并行 tool_calls 归一化、Claude 路线工具后轮次非流式、代理常用参数与错误格式。

// v1Do 调用 /v1，可带额外请求头。
func (e *env) v1Do(path, key string, body any, hdr map[string]string) (int, string) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// oaiAcc 按 OpenAI SDK 的方式累积流式分片：tool_calls 按 index 合并（id / name 出现即设置，arguments 拼接）。
type oaiAcc struct {
	Text, Reasoning string
	Calls           []gateway.ToolCall
	Finish          string
	Usage           map[string]any
	Pings           int
	Errors          []string
	Done            bool
	Chunks          int
}

func accumulate(t *testing.T, sse string) oaiAcc {
	t.Helper()
	var a oaiAcc
	for _, line := range strings.Split(sse, "\n") {
		if strings.HasPrefix(line, ": ping") {
			a.Pings++
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			a.Done = true
			continue
		}
		var c struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage map[string]any `json:"usage"`
			Error map[string]any `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			t.Fatalf("分片不是 JSON: %s", data)
		}
		a.Chunks++
		if c.Error != nil {
			a.Errors = append(a.Errors, fmt.Sprint(c.Error["message"]))
		}
		if c.Usage != nil {
			a.Usage = c.Usage
		}
		if len(c.Choices) == 0 {
			continue
		}
		d := c.Choices[0].Delta
		a.Text += d.Content
		a.Reasoning += d.ReasoningContent
		for _, tc := range d.ToolCalls {
			if tc.Index == nil {
				t.Fatalf("tool_calls 增量必须带 index: %s", data)
			}
			for len(a.Calls) <= *tc.Index {
				a.Calls = append(a.Calls, gateway.ToolCall{})
			}
			cc := &a.Calls[*tc.Index]
			if tc.ID != "" {
				cc.ID = tc.ID
			}
			if tc.Function.Name != "" {
				cc.Function.Name = tc.Function.Name
			}
			cc.Function.Arguments += tc.Function.Arguments
		}
		if f := c.Choices[0].FinishReason; f != nil && *f != "" {
			a.Finish = *f
		}
	}
	return a
}

// v1Env：脚本上游（见 history_replay_test.go 的 scriptUp）+ 一个 API Key。
// 最后一条用户消息以 par: 开头时改由 parallelUp 按风格返回 3 个并行调用；以 nsp: 开头时非流式返回缺 id / 重复 id / 空参数的调用。
func v1Env(t *testing.T) (*env, *scriptUp, string, string) {
	e, up, tok, _ := scriptEnv(t)
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "agent"}))).Key
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		last := lastUserText(body)
		switch {
		case strings.HasPrefix(last, "par:"):
			p := &parallelUp{style: strings.TrimPrefix(last, "par:")}
			if st, _ := body["stream"].(bool); !st {
				return false
			}
			return p.handle(w, r, body)
		case strings.HasPrefix(last, "nsp:"):
			id := `"id":"x1",`
			if last == "nsp:noid" {
				id = ""
			}
			fmt.Fprintf(w, `{"id":"r1","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[`+
				`{%s"type":"function","function":{"name":"a","arguments":""}},{%s"type":"function","function":{"name":"b","arguments":"{\"x\":1}"}},`+
				`{%s"type":"function","function":{"name":"c","arguments":"{bad json"}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`, id, id, id)
			return true
		case last == "bad400":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":{"message":"context length exceeded","type":"invalid_request_error"}}`)
			return true
		}
		return up.handle(w, r, body)
	}
	e.mu.Unlock()
	return e, up, tok, key
}

func lastUserText(body map[string]any) string {
	ms, _ := body["messages"].([]any)
	last := ""
	for _, m := range ms {
		mm, _ := m.(map[string]any)
		if mm["role"] == "user" {
			last, _ = mm["content"].(string)
		}
	}
	return last
}

var v1Tools = []any{map[string]any{"type": "function", "function": map[string]any{"name": "sandbox_exec", "parameters": map[string]any{"type": "object"}}}}

func userMsg(text string) []any { return []any{map[string]any{"role": "user", "content": text}} }

func TestV1ParallelToolCallsStream(t *testing.T) {
	e, _, _, key := v1Env(t)
	var baseURL string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT base_url FROM channels LIMIT 1`).Scan(&baseURL); err != nil {
		t.Fatal(err)
	}
	for _, style := range []string{"std", "zero", "noid", "dupid"} {
		t.Run(style, func(t *testing.T) {
			c, sse := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "stream": true, "messages": userMsg("par:" + style), "tools": v1Tools}, nil)
			if c != 200 {
				t.Fatalf("%d %s", c, sse)
			}
			a := accumulate(t, sse)
			if len(a.Calls) != 3 || !a.Done || a.Finish != "tool_calls" {
				t.Fatalf("应累积出 3 个调用并以 tool_calls 结束: %+v\n%s", a, sse)
			}
			want := []struct{ name, args string }{
				{"sandbox_exec", `{"command":"echo hello-A"}`},
				{"sandbox_exec", `{"command":"echo hello-B; exit 3"}`},
				{"code_run", `{"language":"python","code":"print(42)"}`},
			}
			seen := map[string]bool{}
			for i, w := range want {
				got := a.Calls[i]
				if got.Function.Name != w.name || got.Function.Arguments != w.args {
					t.Fatalf("第 %d 个调用错位: %+v", i, got)
				}
				if got.ID == "" || seen[got.ID] {
					t.Fatalf("id 必须非空且唯一: %+v", a.Calls)
				}
				seen[got.ID] = true
			}
			if a.Usage != nil {
				t.Fatalf("客户端没要 include_usage 时不应转发 usage: %v", a.Usage)
			}
			// 与对话路径的累积器（gateway.Stream → toolAcc）对同一上游得到的调用一致（name / arguments 与顺序）
			out := make(chan gateway.Event, 16)
			go gateway.Stream(context.Background(), gateway.Request{BaseURL: baseURL, APIKey: "sk", Model: "gpt-test",
				Messages: []gateway.Message{{Role: "user", Content: "par:" + style}}, Tools: []gateway.ToolDef{{Name: "sandbox_exec"}}}, out)
			var chat []gateway.ToolCall
			for ev := range out {
				if len(ev.ToolCalls) > 0 {
					chat = ev.ToolCalls
				}
			}
			chat = normalizeToolCalls(chat, 0)
			if len(chat) != 3 {
				t.Fatalf("对话路径应得到 3 个调用: %+v", chat)
			}
			for i := range chat {
				if chat[i].Function != a.Calls[i].Function {
					t.Fatalf("第 %d 个调用与对话路径不一致: /v1 %+v vs 对话 %+v", i, a.Calls[i].Function, chat[i].Function)
				}
			}
		})
	}
	// include_usage：最后带 usage 分片，统一写法（prompt_tokens_details.cached_tokens）
	_, sse := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "stream": true, "stream_options": map[string]any{"include_usage": true},
		"messages": userMsg("par:std"), "tools": v1Tools}, nil)
	a := accumulate(t, sse)
	if a.Usage == nil || a.Usage["prompt_tokens"] != float64(4) || a.Usage["total_tokens"] != float64(5) {
		t.Fatalf("应带统一写法的 usage: %v\n%s", a.Usage, sse)
	}
	if d, _ := a.Usage["prompt_tokens_details"].(map[string]any); d == nil || d["cached_tokens"] != float64(0) {
		t.Fatalf("usage 应带 prompt_tokens_details.cached_tokens: %v", a.Usage)
	}
}

func TestV1NonStreamToolCallsNormalized(t *testing.T) {
	e, _, _, key := v1Env(t)
	for _, v := range []string{"nsp:dup", "nsp:noid"} {
		c, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "messages": userMsg(v), "tools": v1Tools}, nil)
		if c != 200 {
			t.Fatalf("%d %s", c, b)
		}
		var r struct {
			Model   string
			Choices []struct {
				Message      struct{ ToolCalls []gateway.ToolCall `json:"tool_calls"` }
				FinishReason string `json:"finish_reason"`
			}
			Usage map[string]any
		}
		_ = json.Unmarshal([]byte(b), &r)
		tcs := r.Choices[0].Message.ToolCalls
		if r.Model != "gp" || len(tcs) != 3 || r.Choices[0].FinishReason != "tool_calls" {
			t.Fatalf("响应不对: %s", b)
		}
		seen := map[string]bool{}
		for _, tc := range tcs {
			if tc.ID == "" || seen[tc.ID] || tc.Type != "function" {
				t.Fatalf("id 必须非空唯一: %s", b)
			}
			seen[tc.ID] = true
		}
		if tcs[0].Function.Arguments != "{}" || tcs[1].Function.Arguments != `{"x":1}` || tcs[2].Function.Arguments != "{bad json" {
			t.Fatalf("空参数应补 {}，非法 JSON 原样保留（不替换成空参数）: %s", b)
		}
		if r.Usage["total_tokens"] != float64(10) {
			t.Fatalf("usage 应补 total_tokens: %v", r.Usage)
		}
	}
}

// Claude 路线工具结果之后的轮次：上游改走非流式，/v1 合成 SSE；与非 Claude 模型（上游流式）累积结果一致。
func TestV1ClaudeNoStreamAfterTools(t *testing.T) {
	old := sseKeepAliveEvery
	sseKeepAliveEvery = 30 * time.Millisecond
	t.Cleanup(func() { sseKeepAliveEvery = old })
	e, up, _, key := v1Env(t)
	afterTools := []any{
		map[string]any{"role": "user", "content": "go 请执行"},
		map[string]any{"role": "assistant", "content": "R1文本", "tool_calls": []any{
			map[string]any{"id": "toolu_bdrk_A", "type": "function", "function": map[string]any{"name": "sandbox_exec", "arguments": `{"command":"echo hello-A"}`}},
			map[string]any{"id": "toolu_bdrk_B", "type": "function", "function": map[string]any{"name": "sandbox_exec", "arguments": `{"command":"echo hello-B"}`}}}},
		map[string]any{"role": "tool", "tool_call_id": "toolu_bdrk_A", "content": "hello-A"},
		map[string]any{"role": "tool", "tool_call_id": "toolu_bdrk_B", "content": "hello-B"},
	}
	run := func(model string, msgs []any) (oaiAcc, []scriptReq) {
		n := len(up.list())
		c, sse := e.v1Do("/v1/chat/completions", key, map[string]any{"model": model, "stream": true, "stream_options": map[string]any{"include_usage": true},
			"messages": msgs, "tools": v1Tools}, nil)
		if c != 200 {
			t.Fatalf("%d %s", c, sse)
		}
		return accumulate(t, sse), up.list()[n:]
	}
	aCl, reqs := run("cl", afterTools)
	if len(reqs) != 1 || reqs[0].Stream || reqs[0].LastRole != "tool" {
		t.Fatalf("Claude 路线工具后轮次应以非流式请求上游: %+v", reqs)
	}
	if _, has := reqs[0].Body["stream_options"]; has {
		t.Fatal("非流式请求不应带 stream_options")
	}
	aGp, reqs := run("gp", afterTools)
	if len(reqs) != 1 || !reqs[0].Stream {
		t.Fatalf("非 Claude 模型应保持流式: %+v", reqs)
	}
	if aCl.Text != "R2文本" || aCl.Text != aGp.Text || aCl.Finish != "tool_calls" || aCl.Finish != aGp.Finish || !aCl.Done {
		t.Fatalf("正文 / 结束原因应一致: cl=%+v gp=%+v", aCl, aGp)
	}
	if len(aCl.Calls) != 1 || aCl.Calls[0].Function != aGp.Calls[0].Function || aCl.Calls[0].ID != "toolu_bdrk_C" {
		t.Fatalf("工具调用应一致: cl=%+v gp=%+v", aCl.Calls, aGp.Calls)
	}
	// usage：Anthropic 风格缓存读写统一为 OpenAI 写法，两条路线一致
	if jsonStr(aCl.Usage) != jsonStr(aGp.Usage) || aCl.Usage["prompt_tokens"] != float64(100) {
		t.Fatalf("usage 应一致: %v vs %v", aCl.Usage, aGp.Usage)
	}
	if d := aCl.Usage["prompt_tokens_details"].(map[string]any); d["cached_tokens"] != float64(60) || d["cache_write_tokens"] != float64(20) {
		t.Fatalf("缓存 token 不对: %v", aCl.Usage)
	}
	// 第一轮（最后一条是用户消息）仍然流式
	if _, reqs := run("cl", userMsg("go 请执行")); !reqs[0].Stream {
		t.Fatal("第一轮应流式")
	}
	// 非流式等待期间发心跳；上游非流式失败时在流内给出 OpenAI 风格的 error 分片
	up.mu.Lock()
	up.delay = 200 * time.Millisecond
	up.mu.Unlock()
	if a, _ := run("cl", afterTools); a.Pings == 0 || a.Text != "R2文本" {
		t.Fatalf("等待期间应有心跳且结果不变: %+v", a)
	}
	up.mu.Lock()
	up.failNS = true
	up.mu.Unlock()
	c, sse := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "cl", "stream": true, "messages": afterTools}, nil)
	if a := accumulate(t, sse); c != 200 || len(a.Errors) == 0 || !a.Done {
		t.Fatalf("已开始输出（心跳）后失败应以 error 分片结束: %d %s", c, sse)
	}
	// 客户端非流式请求：Claude 路线直接返回 JSON
	up.mu.Lock()
	up.delay, up.failNS = 0, false
	up.mu.Unlock()
	c, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "cl", "messages": afterTools}, nil)
	if c != 200 || !strings.Contains(b, `"toolu_bdrk_C"`) || !strings.Contains(b, `"finish_reason":"tool_calls"`) {
		t.Fatalf("非流式响应不对: %d %s", c, b)
	}
}

func TestV1ParamsErrorsAndSource(t *testing.T) {
	e, up, tok, key := v1Env(t)
	// 参数兼容：max_completion_tokens → max_tokens；没有 tools 时去掉 tool_choice / parallel_tool_calls；developer → system；reasoning_effort 透传
	c, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "max_completion_tokens": 77, "tool_choice": "auto", "parallel_tool_calls": true,
		"reasoning_effort": "high", "messages": []any{map[string]any{"role": "developer", "content": "rules"}, map[string]any{"role": "user", "content": "hi"}}}, nil)
	if c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	got := up.list()[len(up.list())-1].Body
	if got["max_tokens"] != float64(77) || got["max_completion_tokens"] != nil || got["tool_choice"] != nil || got["parallel_tool_calls"] != nil || got["reasoning_effort"] != "high" {
		t.Fatalf("上游请求体不对: %v", got)
	}
	if got["messages"].([]any)[0].(map[string]any)["role"] != "system" {
		t.Fatalf("developer 应改为 system: %v", got["messages"])
	}
	// 带 tools 时 tool_choice / parallel_tool_calls 原样透传
	e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "tool_choice": "required", "parallel_tool_calls": false, "tools": v1Tools, "messages": userMsg("hi")}, nil)
	got = up.list()[len(up.list())-1].Body
	if got["tool_choice"] != "required" || got["parallel_tool_calls"] != false {
		t.Fatalf("tool_choice / parallel_tool_calls 应透传: %v", got)
	}
	// 错误：OpenAI 格式
	type oerr struct {
		Error struct {
			Message, Type, Code string
			Param               *string
		}
	}
	c, b = e.v1Do("/v1/chat/completions", key, map[string]any{"model": "nope", "messages": userMsg("hi")}, nil)
	if r := jsonOf[oerr]([]byte(b)); c != 404 || r.Error.Type != "invalid_request_error" || r.Error.Code != "model_not_found" || r.Error.Param == nil || *r.Error.Param != "model" {
		t.Fatalf("未知模型: %d %s", c, b)
	}
	c, b = e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp"}, nil)
	if r := jsonOf[oerr]([]byte(b)); c != 400 || r.Error.Type != "invalid_request_error" {
		t.Fatalf("缺 messages: %d %s", c, b)
	}
	c, b = e.v1Do("/v1/chat/completions", "lx-bogus", map[string]any{"model": "gp", "messages": userMsg("hi")}, nil)
	if r := jsonOf[oerr]([]byte(b)); c != 401 || r.Error.Type != "authentication_error" {
		t.Fatalf("无效 Key: %d %s", c, b)
	}
	c, b = e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "stream": true, "messages": userMsg("bad400")}, nil)
	if r := jsonOf[oerr]([]byte(b)); c != 400 || r.Error.Type != "invalid_request_error" || r.Error.Message != "context length exceeded" {
		t.Fatalf("上游 4xx 应转成 OpenAI 格式并保留说明: %d %s", c, b)
	}
	// /v1/models：只列对话模型，带上下文长度等可选字段
	cm, mb := e.call("GET", "/v1/models", key, nil)
	if cm != 200 || !strings.Contains(string(mb), `"id":"gp"`) || !strings.Contains(string(mb), `"object":"model"`) {
		t.Fatalf("/v1/models: %d %s", cm, mb)
	}

	// 用量来源：API Key 记 api；自报 X-Lunaris-Source: agent 记 agent
	var uid string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&uid)
	_ = tok
	_, _ = e.s.DB.Exec(t.Context(), `DELETE FROM usage_records`)
	e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "messages": userMsg("hi")}, nil)
	e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "stream": true, "messages": userMsg("hi")}, map[string]string{"X-Lunaris-Source": "agent"})
	rows, _ := e.s.DB.Query(t.Context(), `SELECT COALESCE(source,'')||'/'||COALESCE(client,'')||'/'||COALESCE(scene,'') FROM usage_records WHERE user_id=$1 ORDER BY id`, uid)
	var srcs []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		srcs = append(srcs, s)
	}
	rows.Close()
	if strings.Join(srcs, ",") != "api/api/api,agent/agent/agent" {
		t.Fatalf("usage_records.source / client / scene 应为 api,agent: %v", srcs)
	}
}
