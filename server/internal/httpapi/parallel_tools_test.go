package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// parallelUp 是能一次返回多个并行 tool_calls 的假上游：第一轮（还没有 tool 消息）按 style 发出 3 个调用，
// 之后的请求记录下来并回复一句话。
type parallelUp struct {
	mu    sync.Mutex
	style string // std：index 0/1/2；zero：全部 index 0 靠 id 区分；noid：不带 id；dupid：三个调用同一个 id
	reqs  []map[string]any
}

func (p *parallelUp) handle(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
	stream, _ := body["stream"].(bool)
	if !stream {
		return false // 标题生成等非流式请求交给默认逻辑
	}
	hasTool := false
	for _, m := range body["messages"].([]any) {
		if m.(map[string]any)["role"] == "tool" {
			hasTool = true
		}
	}
	p.mu.Lock()
	p.reqs = append(p.reqs, body)
	style := p.style
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
	if hasTool {
		send(`{"choices":[{"delta":{"content":"完成"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return true
	}
	calls := []struct{ name, a1, a2 string }{
		{"sandbox_exec", `{"command":"echo hel`, `lo-A"}`},
		{"sandbox_exec", `{"command":"echo hello-B; `, `exit 3"}`},
		{"code_run", `{"language":"python",`, `"code":"print(42)"}`},
	}
	for i, c := range calls {
		idx, id := i, fmt.Sprintf(`"id":"call_%d",`, i+1)
		switch style {
		case "zero":
			idx = 0
		case "noid":
			id = ""
		case "dupid":
			id = `"id":"same",`
		}
		send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,%s"function":{"name":%q,"arguments":%q}}]}}]}`, idx, id, c.name, c.a1))
		send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"function":{"arguments":%q}}]}}]}`, idx, c.a2))
	}
	send(`{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1}}`)
	fmt.Fprint(w, "data: [DONE]\n\n")
	return true
}

type sseEvent struct{ Event, Data string }

func parseSSE(s string) []sseEvent {
	var out []sseEvent
	ev := ""
	for _, line := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			ev = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			out = append(out, sseEvent{ev, v})
		}
	}
	return out
}

func TestParallelToolCallsInCodeSession(t *testing.T) {
	for _, style := range []string{"std", "zero", "noid", "dupid"} {
		t.Run(style, func(t *testing.T) {
			e, _, tok := m5Setup(t)
			rt := &fakeRT{}
			e.codeSandbox(t, tok, rt)
			up := &parallelUp{style: style}
			e.mu.Lock()
			e.hook = up.handle
			e.mu.Unlock()
			cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"})

			s := e.streamChat(tok, cs.ID, map[string]any{"text": "parallel please", "model": "demo", "tools": []string{}}, nil)

			// ---- 发回上游的第二次请求：assistant 带 3 个调用，紧跟 3 条 tool 消息，id 一一对应且内容完整 ----
			if len(up.reqs) != 2 {
				t.Fatalf("上游应收到 2 次请求，实际 %d\n%s", len(up.reqs), s)
			}
			msgs := up.reqs[1]["messages"].([]any)
			ai := -1
			for i, m := range msgs {
				if m.(map[string]any)["role"] == "assistant" {
					ai = i
				}
			}
			if ai < 0 {
				t.Fatalf("没有 assistant 消息: %v", msgs)
			}
			asst := msgs[ai].(map[string]any)
			tcs := asst["tool_calls"].([]any)
			if len(tcs) != 3 {
				t.Fatalf("assistant 应带 3 个 tool_calls: %v", tcs)
			}
			tools := msgs[ai+1:]
			if len(tools) != 3 {
				t.Fatalf("assistant 之后应紧跟 3 条 tool 消息: %v", tools)
			}
			seen := map[string]bool{}
			wantIn := [][]string{
				{"退出码：0", "hello-A"},
				{"退出码：3", "partial", "boom: failed"}, // 非零退出码、stdout 与 stderr 都要进 content
				{"退出码：0", "42"},
			}
			wantName := []string{"sandbox_exec", "sandbox_exec", "code_run"}
			for i, tm := range tools {
				m := tm.(map[string]any)
				call := tcs[i].(map[string]any)
				id, _ := call["id"].(string)
				if id == "" || seen[id] {
					t.Fatalf("tool_call id 必须非空且唯一: %q (%v)", id, tcs)
				}
				seen[id] = true
				if m["role"] != "tool" || m["tool_call_id"] != id {
					t.Fatalf("第 %d 条 tool 消息的 tool_call_id 与调用不对应: %v / %v", i, m, call)
				}
				if call["function"].(map[string]any)["name"] != wantName[i] {
					t.Fatalf("第 %d 个调用名称错位: %v", i, call)
				}
				content, _ := m["content"].(string)
				for _, w := range wantIn[i] {
					if !strings.Contains(content, w) {
						t.Fatalf("第 %d 条 tool 内容缺少 %q（应是完整输出）: %q", i, w, content)
					}
				}
			}
			// 每个调用的参数完整（没有错位 / 丢失）
			var a0, a1 struct{ Command string }
			_ = json.Unmarshal([]byte(tcs[0].(map[string]any)["function"].(map[string]any)["arguments"].(string)), &a0)
			_ = json.Unmarshal([]byte(tcs[1].(map[string]any)["function"].(map[string]any)["arguments"].(string)), &a1)
			if a0.Command != "echo hello-A" || a1.Command != "echo hello-B; exit 3" {
				t.Fatalf("参数错位: %q %q", a0.Command, a1.Command)
			}

			// ---- SSE：tool.result 带完整 output，同时保留 summary / error ----
			results := map[string]map[string]any{}
			for _, ev := range parseSSE(s) {
				if ev.Event == "tool.result" {
					var d map[string]any
					_ = json.Unmarshal([]byte(ev.Data), &d)
					results[d["id"].(string)] = d
				}
			}
			if len(results) != 3 {
				t.Fatalf("应有 3 个 tool.result: %v\n%s", results, s)
			}
			for i, tm := range tools {
				m := tm.(map[string]any)
				d := results[m["tool_call_id"].(string)]
				if d == nil {
					t.Fatalf("tool.result 缺少 id=%v", m["tool_call_id"])
				}
				if d["output"] != m["content"] {
					t.Fatalf("tool.result.output 应与发给模型的 content 一致: %v vs %v", d["output"], m["content"])
				}
				if sum, _ := d["summary"].(string); !strings.HasPrefix(sum, "退出码") {
					t.Fatalf("summary 字段应保留（第 %d 个）: %v", i, d)
				}
			}
		})
	}
}

func TestToolContentFor(t *testing.T) {
	if got := toolContentFor("  \n"); strings.TrimSpace(got) == "" {
		t.Fatal("空结果不应原样发给模型")
	}
	long := strings.Repeat("头", 25000) + strings.Repeat("尾", 25000)
	got := toolContentFor(long)
	r := []rune(got)
	if len(r) > toolOutputMax+100 || !strings.HasPrefix(got, "头") || !strings.HasSuffix(got, "尾") || !strings.Contains(got, "已省略") && !strings.Contains(got, "中间省略") {
		t.Fatalf("超长输出应保留头尾并标注省略: len=%d", len(r))
	}
	if toolContentFor("退出码：0\n") != "退出码：0\n" {
		t.Fatal("正常输出不应被改动")
	}
}
