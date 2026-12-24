package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// 混合模式换模型：选中的模型在输出前失败时换下一个备选，只按实际回答的模型记用量；最多换 2 个；已开始输出后不换。
func TestHybridModelFallback(t *testing.T) {
	e := newREnv(t)
	routeBreaker.reset()
	bad := errUp(t, 500)
	good := okUp(t, "from-good")
	broken := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	chBad := e.channel(t, "bad", bad.srv.URL)
	for _, m := range []string{"b1", "b2", "b3"} {
		e.model(t, m, chBad, nil)
	}
	e.model(t, "ok", e.channel(t, "good", good.srv.URL), nil)
	e.model(t, "half", e.channel(t, "broken", broken.srv.URL), nil)
	set := func(slugs ...string) {
		routeBreaker.reset()
		if c, b := e.call("PUT", api5+"/platform/settings/hybrid_routing", e.tok, map[string]any{"enabled": true, "slots": map[string]any{"standard": slugs}}); c != 204 {
			t.Fatalf("设置: %d %s", c, b)
		}
	}
	usage := func() (n int) {
		if err := e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage_records`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}

	set("b1", "ok")
	before := usage()
	code, out := e.send("auto", nil)
	if code != 200 || !strings.Contains(out, "from-good") || strings.Contains(out, "event: error") || strings.Count(out, "event: model.routed") != 2 || !strings.Contains(out, "原模型不可用已切换") {
		t.Fatalf("应换到 ok: %d %s", code, out)
	}
	if got := usage() - before; got != 1 {
		t.Fatalf("只应记一次用量，得到 %d", got)
	}
	var model, routed string
	if err := e.s.DB.QueryRow(context.Background(), `SELECT model_slug, content->'routed'->>'model' FROM messages WHERE role='assistant' ORDER BY created_at DESC LIMIT 1`).Scan(&model, &routed); err != nil || model != "ok" || routed != "ok" {
		t.Fatalf("消息应记实际模型: %q %q %v", model, routed, err)
	}

	// 最多换 2 个：第 4 个可用模型不会被尝试
	set("b1", "b2", "b3", "ok")
	hits := good.hits.Load()
	if _, out := e.send("auto", nil); !strings.Contains(out, "event: error") || good.hits.Load() != hits || strings.Count(out, "event: model.routed") != 3 {
		t.Fatalf("应在换 2 次后报错: %s", out)
	}

	// 已经开始输出后不换
	set("half", "ok")
	hits = good.hits.Load()
	if _, out := e.send("auto", nil); !strings.Contains(out, "partial") || good.hits.Load() != hits || strings.Count(out, "event: model.routed") != 1 {
		t.Fatalf("输出后不应换模型: %s", out)
	}
}
