package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// 上游在每个分片里都带累计用量：整次调用只按最后一次计费。
func TestCumulativeStreamUsageChargedOnce(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	exec := func(q string) {
		if _, err := e.s.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE models SET price_input_per_m=100, price_output_per_m=100`)
	exec(`INSERT INTO credit_accounts(user_id,balance,balance_micro) SELECT id,1000,100000000 FROM users ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)
	cut := false // true：最后一个分片之后直接断开连接
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		if s, _ := body["stream"].(bool); !s {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 1; i <= 50; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":%d}}\n\n", i)
		}
		if cut {
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":0,\"completion_tokens\":0}}\n\ndata: [DONE]\n\n")
		return true
	}
	e.mu.Unlock()

	const want = int64(105000) // (1000 + 50) × 100 / 1M = 0.105
	for i, c := range []bool{false, true} {
		cut = c
		exec(`DELETE FROM usage_records`)
		chat := newChat5(e, tok)
		e.sendWith(tok, chat, map[string]any{"text": "hi", "model": "demo", "search": "off"}, nil)
		var n, in, out, cost int64
		if err := e.s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cost_micro),0) FROM usage_records WHERE chat_id=$1`, chat).Scan(&n, &in, &out, &cost); err != nil {
			t.Fatal(err)
		}
		if n != 1 || in != 1000 || out != 50 || cost != want {
			t.Errorf("第 %d 次（中断=%v）：%d 条记录，输入 %d 输出 %d 费用 %d；应为 1 条 1000/50/%d", i+1, c, n, in, out, cost, want)
		}
	}
}
