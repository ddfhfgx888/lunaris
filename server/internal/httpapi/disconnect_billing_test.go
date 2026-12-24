package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type bill struct {
	Rows, In, Out, Cost, Balance int64
	Status                       string
}

const startBalance = int64(100_000_000)

// readBill 等用量记录出现（断开后的结算在请求结束时写入），再多等一会儿确认没有第二次。
func readBill(t *testing.T, e *env, wantRows int64) (b bill) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := e.s.DB.QueryRow(context.Background(), `SELECT count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cost_micro),0)::bigint, COALESCE(max(status),''),
			(SELECT max(balance_micro) FROM credit_accounts) FROM usage_records`).Scan(&b.Rows, &b.In, &b.Out, &b.Cost, &b.Status, &b.Balance); err != nil {
			t.Fatal(err)
		}
		if (wantRows > 0 && b.Rows >= wantRows) || time.Now().After(deadline) {
			break
		}
		if wantRows == 0 && time.Now().After(deadline.Add(-4*time.Second)) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	var n int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage_records`).Scan(&n)
	if n != b.Rows {
		t.Errorf("用量记录从 %d 变成 %d：重复结算", b.Rows, n)
	}
	return b
}

func fund(t *testing.T, e *env) {
	t.Helper()
	for _, q := range []string{`UPDATE models SET price_input_per_m=100, price_output_per_m=100`,
		fmt.Sprintf(`INSERT INTO credit_accounts(user_id,balance,balance_micro) SELECT id,1000,%d FROM users ON CONFLICT (user_id) DO UPDATE SET balance_micro=%d`, startBalance, startBalance)} {
		if _, err := e.s.DB.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// /v1 流式：收完正文、在用量之前断开，按已收到的内容估算并只扣一次；上游从不给用量时同样入账。
func TestV1StreamWithoutUsageIsBilled(t *testing.T) {
	words := strings.Repeat("word ", 400)
	prompt := strings.Repeat("长输入 ", 1000)
	for _, cut := range []bool{true, false} {
		t.Run(fmt.Sprintf("cut=%v", cut), func(t *testing.T) {
			e, _, tok := m5Setup(t)
			fund(t, e)
			key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "cli"}))).Key
			e.mu.Lock()
			e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", words)
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"END\"},\"finish_reason\":\"stop\"}]}\n\n")
				w.(http.Flusher).Flush()
				if cut { // 对方会在这里断开，用量永远发不出去
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
					}
					return true
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
				return true
			}
			e.mu.Unlock()
			bb, _ := json.Marshal(map[string]any{"model": "demo", "stream": true, "messages": []any{map[string]any{"role": "user", "content": prompt}}})
			req, _ := http.NewRequest("POST", e.srv.URL+"/v1/chat/completions", bytes.NewReader(bb))
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			buf, got := make([]byte, 4096), ""
			for !strings.Contains(got, "END") {
				n, err := resp.Body.Read(buf)
				got += string(buf[:n])
				if err != nil {
					break
				}
			}
			if !cut {
				_, _ = io.Copy(io.Discard, resp.Body)
			}
			resp.Body.Close()

			b := readBill(t, e, 1)
			in, out := int64(estimateTextTokens(prompt)), int64(estimateTextTokens(words+"END"))
			want := (in + out) * 100
			if b.Rows != 1 || b.In != in || b.Out != out || b.Cost != want || b.Balance != startBalance-want {
				t.Errorf("%+v；应为 1 条，输入 %d 输出 %d 费用 %d", b, in, out, want)
			}
			if wantStatus := map[bool]string{true: "stopped", false: "done"}[cut]; b.Status != wantStatus {
				t.Errorf("状态 %q，应为 %q", b.Status, wantStatus)
			}
		})
	}
}

// 上游一开始就断开、没有任何内容：不收费。
func TestV1StreamWithoutContentIsFree(t *testing.T) {
	e, _, tok := m5Setup(t)
	fund(t, e)
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "cli"}))).Key
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
		return true
	}
	e.mu.Unlock()
	e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	if b := readBill(t, e, 0); b.Rows != 0 || b.Balance != startBalance {
		t.Errorf("没有内容却入账: %+v", b)
	}
}

func TestV1EstimateInputIgnoresAttachments(t *testing.T) {
	img := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + strings.Repeat("A", 1<<20)}}
	n := v1EstimateInput(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hi"}, img}}}})
	if n > v1ImageTokens+10 {
		t.Errorf("图片按 base64 长度估算了: %d", n)
	}
}

// 朗读：听到一半断开按整次收费；上游自己中途断开不收费。
func TestSpeechBilledOnceAudioStarts(t *testing.T) {
	for _, who := range []string{"client", "upstream", "nobody"} {
		t.Run(who, func(t *testing.T) {
			e, _, tok := m5Setup(t)
			fund(t, e)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "audio/mpeg")
				for i := range 40 {
					if who == "upstream" && i == 10 {
						panic(http.ErrAbortHandler)
					}
					if _, err := w.Write(make([]byte, 4096)); err != nil {
						return
					}
					w.(http.Flusher).Flush()
					time.Sleep(10 * time.Millisecond)
				}
			}))
			defer up.Close()
			ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": "tts", "baseUrl": up.URL, "keys": []string{"sk"}})))
			if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "tts-1", "channelId": ch.ID, "upstreamName": "tts-1", "capabilities": []string{"tts"}, "pricePerCall": 0.5}); c != 201 {
				t.Fatalf("模型: %d %s", c, b)
			}
			if _, err := e.s.DB.Exec(context.Background(), `UPDATE models SET price_per_call=0.5 WHERE slug='tts-1'`); err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("POST", e.srv.URL+api5+"/speech", strings.NewReader(`{"text":"你好，世界"}`))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 200 {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("朗读: %d %s", resp.StatusCode, b)
			}
			if who == "client" {
				_, _ = io.ReadFull(resp.Body, make([]byte, 8192))
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
			}
			resp.Body.Close()
			rows, cost := int64(1), int64(500_000)
			if who == "upstream" {
				rows, cost = 0, 0
			}
			if b := readBill(t, e, rows); b.Rows != rows || b.Cost != cost || b.Balance != startBalance-cost {
				t.Errorf("%+v；应为 %d 条、费用 %d", b, rows, cost)
			}
		})
	}
}
