package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 用不同风格的假上游流式返回并行 tool_calls，检查累积结果的 id / name / arguments 一一对应。
func streamCalls(t *testing.T, chunks []string) []ToolCall {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	out := make(chan Event, 16)
	go Stream(context.Background(), Request{BaseURL: srv.URL, APIKey: "k", Model: "m"}, out)
	var calls []ToolCall
	for e := range out {
		if e.Err != nil {
			t.Fatal(e.Err)
		}
		if len(e.ToolCalls) > 0 {
			calls = e.ToolCalls
		}
	}
	return calls
}

func tc(index int, id, name, args string) string {
	f := fmt.Sprintf(`"function":{"name":%q,"arguments":%q}`, name, args)
	idPart := ""
	if id != "" {
		idPart = fmt.Sprintf(`"id":%q,`, id)
	}
	return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,%s%s}]}}]}`, index, idPart, f)
}

func check(t *testing.T, calls []ToolCall, want [][3]string) {
	t.Helper()
	if len(calls) != len(want) {
		t.Fatalf("调用数 %d，期望 %d: %+v", len(calls), len(want), calls)
	}
	for i, w := range want {
		c := calls[i]
		if c.ID != w[0] || c.Function.Name != w[1] || c.Function.Arguments != w[2] {
			t.Fatalf("第 %d 个调用不对: %+v，期望 %v", i, c, w)
		}
	}
}

func TestStreamParallelToolCallsStandardIndex(t *testing.T) {
	// 标准写法：index 0/1/2 交错到达，参数分片
	calls := streamCalls(t, []string{
		tc(0, "call_a", "sandbox_exec", `{"command":`),
		tc(1, "call_b", "code_run", `{"language":"py`),
		tc(2, "call_c", "sandbox_read_file", `{"path":"a.txt"}`),
		tc(0, "", "", `"echo 1"}`),
		tc(1, "", "", `thon","code":"print(1)"}`),
	})
	check(t, calls, [][3]string{
		{"call_a", "sandbox_exec", `{"command":"echo 1"}`},
		{"call_b", "code_run", `{"language":"python","code":"print(1)"}`},
		{"call_c", "sandbox_read_file", `{"path":"a.txt"}`},
	})
}

func TestStreamParallelToolCallsAllIndexZero(t *testing.T) {
	// 部分转发网关（Claude 转 OpenAI 格式）把所有并行调用都写成 index 0，靠 id 区分
	calls := streamCalls(t, []string{
		tc(0, "toolu_1", "sandbox_exec", `{"command":`),
		tc(0, "", "", `"echo 1"}`),
		tc(0, "toolu_2", "sandbox_exec", `{"command":`),
		tc(0, "", "", `"echo 2"}`),
		tc(0, "toolu_3", "code_run", `{"language":"bash","code":"ls"}`),
	})
	check(t, calls, [][3]string{
		{"toolu_1", "sandbox_exec", `{"command":"echo 1"}`},
		{"toolu_2", "sandbox_exec", `{"command":"echo 2"}`},
		{"toolu_3", "code_run", `{"language":"bash","code":"ls"}`},
	})
}

func TestStreamParallelToolCallsRepeatedIDAndNoID(t *testing.T) {
	// 每个分片都重复同一个 id：仍是同一个调用
	calls := streamCalls(t, []string{
		tc(0, "x1", "sandbox_exec", `{"command":`),
		tc(0, "x1", "", `"echo 1"}`),
		tc(1, "x2", "sandbox_exec", `{"command":"echo 2"}`),
	})
	check(t, calls, [][3]string{
		{"x1", "sandbox_exec", `{"command":"echo 1"}`},
		{"x2", "sandbox_exec", `{"command":"echo 2"}`},
	})
	// 没有 id、同一 index 上 name 再次出现（上一个调用的参数已完整）：新调用
	calls = streamCalls(t, []string{
		tc(0, "", "sandbox_exec", `{"command":"echo 1"}`),
		tc(0, "", "sandbox_exec", `{"command":"echo 2"}`),
	})
	check(t, calls, [][3]string{
		{"", "sandbox_exec", `{"command":"echo 1"}`},
		{"", "sandbox_exec", `{"command":"echo 2"}`},
	})
}

func TestStreamToolCallEmptyArgs(t *testing.T) {
	calls := streamCalls(t, []string{tc(0, "c", "list_threads", ``)})
	check(t, calls, [][3]string{{"c", "list_threads", `{}`}})
	if !strings.Contains(calls[0].Type, "function") {
		t.Fatal("type 应为 function")
	}
}
