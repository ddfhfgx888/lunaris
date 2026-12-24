package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 各协议渠道的端到端（模拟上游）：建渠道 → 配模型路由 → 站内对话 → 计量。不连任何真实厂商。

func TestProviderChannelsEndToEnd(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})

	type tc struct {
		provider string
		key      string
		extra    map[string]any
		model    string // 上游模型名
		handler  http.HandlerFunc
		wantPath string
		in, out  int
		cached   int
	}
	var gotPath, gotAuth atomic.Value
	rec := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			gotPath.Store(r.URL.RequestURI())
			gotAuth.Store(r.Header.Get("Authorization") + "|" + r.Header.Get("x-api-key") + "|" + r.Header.Get("x-goog-api-key") + "|" + r.Header.Get("api-key"))
			h(w, r)
		}
	}
	cases := []tc{
		{"gemini", "AIza-test", nil, "gemini-2.5-flash", rec(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"gemini-says-hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":4,"cachedContentTokenCount":10}}`+"\n\n")
		}), "/models/gemini-2.5-flash:streamGenerateContent?alt=sse", 30, 4, 10},
		{"anthropic", "sk-ant-test", nil, "claude-sonnet-4-6", rec(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: message_start\ndata: "+`{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":5,"cache_read_input_tokens":20,"output_tokens":1}}}`+"\n\n")
			fmt.Fprint(w, "event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"anthropic-says-hi"}}`+"\n\n")
			fmt.Fprint(w, "event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":6}}`+"\n\n")
		}), "/v1/messages", 25, 6, 20},
		{"vertex", "AQ.express-key", nil, "gemini-2.5-flash", rec(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"vertex-says-hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3}}`+"\n\n")
		}), "/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse", 12, 3, 0},
		{"azure", "az-key", map[string]any{"cfg": map[string]any{"deployments": map[string]string{"gpt-4o": "prod-4o"}}}, "gpt-4o", rec(func(w http.ResponseWriter, r *http.Request) {
			sseChunks(w, `{"choices":[{"delta":{"content":"azure-says-hi"}}]}`, `{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":2}}`)
		}), "/openai/v1/chat/completions", 9, 2, 0},
	}
	for i, c := range cases {
		srv := httptest.NewServer(c.handler)
		base := srv.URL
		switch c.provider {
		case "anthropic":
			base += "/v1"
		case "gemini":
			base += ""
		case "vertex":
			base += ""
		}
		body := map[string]any{"name": "ch-" + c.provider, "baseUrl": base, "keys": []string{c.key}, "provider": c.provider}
		if c.extra != nil {
			body["extra"] = c.extra
		}
		code, b := e.call("POST", api5+"/platform/channels", e.tok, body)
		if code != 201 {
			t.Fatalf("%s 建渠道：%d %s", c.provider, code, b)
		}
		chID := jsonOf[struct{ ID string }](b).ID
		slug := "m-" + c.provider
		mid := e.model(t, slug, chID, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1})
		e.routes(t, mid, map[string]any{"channelId": chID, "upstreamName": c.model})
		code, out := e.send(slug, nil)
		srv.Close()
		if code != 200 || !strings.Contains(out, c.provider+"-says-hi") {
			t.Fatalf("%s 对话：%d %s", c.provider, code, out)
		}
		if p, _ := gotPath.Load().(string); !strings.HasSuffix(p, c.wantPath) {
			t.Errorf("%s 请求路径 %q，期望以 %q 结尾", c.provider, p, c.wantPath)
		}
		var in, outTok, cached int
		if err := e.s.DB.QueryRow(ctx, `SELECT input_tokens, output_tokens, cached_input_tokens FROM usage_records ORDER BY id DESC LIMIT 1`).Scan(&in, &outTok, &cached); err != nil {
			t.Fatalf("%s 用量：%v", c.provider, err)
		}
		if in != c.in || outTok != c.out || cached != c.cached {
			t.Errorf("%s 计量 in=%d out=%d cached=%d，期望 %d/%d/%d", c.provider, in, outTok, cached, c.in, c.out, c.cached)
		}
		_ = i
	}
	if a, _ := gotAuth.Load().(string); !strings.HasSuffix(a, "|az-key") {
		t.Errorf("Azure 应用 api-key 头：%q", a)
	}

	// 密钥不会通过接口回显，渠道列表带 provider
	code, b := e.call("GET", api5+"/platform/channels", e.tok, nil)
	if code != 200 || strings.Contains(string(b), "AIza-test") || strings.Contains(string(b), "sk-ant-test") || strings.Contains(string(b), "az-key") {
		t.Fatalf("渠道列表不能含密钥：%d", code)
	}
	if !strings.Contains(string(b), `"provider":"azure"`) || !strings.Contains(string(b), `"provider":"gemini"`) {
		t.Fatalf("渠道列表应带 provider：%s", b)
	}
}

func TestProviderChannelValidation(t *testing.T) {
	e := newREnv(t)
	post := func(body map[string]any) int {
		c, _ := e.call("POST", api5+"/platform/channels", e.tok, body)
		return c
	}
	if post(map[string]any{"name": "x", "baseUrl": "https://a.example", "keys": []string{"k"}, "provider": "cohere"}) != 400 {
		t.Error("未知 provider 应 400")
	}
	if post(map[string]any{"name": "x", "keys": []string{"k"}, "provider": "azure"}) != 400 {
		t.Error("Azure 必须填端点")
	}
	if post(map[string]any{"name": "x", "keys": []string{`{"accessKeyId":"A","secretAccessKey":"S"}`}, "provider": "bedrock"}) != 400 {
		t.Error("Bedrock 访问密钥必须配区域")
	}
	if post(map[string]any{"name": "x", "keys": []string{`{"accessKeyId":"A"}`}, "provider": "bedrock", "extra": map[string]any{"cfg": map[string]any{"region": "us-east-1"}}}) != 400 {
		t.Error("Bedrock 凭据 JSON 缺字段应 400")
	}
	if post(map[string]any{"name": "x", "keys": []string{`{"client_email":"a@b"}`}, "provider": "vertex"}) != 400 {
		t.Error("Vertex 服务账号 JSON 无效应 400")
	}
	if post(map[string]any{"name": "x", "keys": []string{"k"}, "provider": "gemini", "extra": map[string]any{"cfg": map[string]any{"region": "us-east-1"}}}) != 400 {
		t.Error("cfg 字段与协议不匹配应 400")
	}
	if post(map[string]any{"name": "x", "keys": []string{"k"}, "provider": "gemini", "upstreamType": "openrouter"}) != 400 {
		t.Error("原生协议不能再设 OpenRouter 类型")
	}
	if post(map[string]any{"name": "ok-bedrock", "keys": []string{"ABSK-bearer-key"}, "provider": "bedrock", "extra": map[string]any{"cfg": map[string]any{"region": "us-east-1"}}}) != 201 {
		t.Error("Bedrock API Key + 区域应可创建（不需要 Base URL）")
	}
	if post(map[string]any{"name": "ok-gemini", "keys": []string{"k"}, "provider": "gemini"}) != 201 {
		t.Error("Gemini 不填 Base URL 应可创建")
	}
	// 老接口完全不变：不传 provider = openai，必须有 Base URL
	if post(map[string]any{"name": "old", "baseUrl": "https://example.com/v1", "keys": []string{"k"}}) != 201 || post(map[string]any{"name": "old2", "keys": []string{"k"}}) != 400 {
		t.Error("OpenAI 兼容渠道的创建规则不应改变")
	}
}

func TestProviderBaseURLGuard(t *testing.T) {
	prod := &Server{Deps: Deps{AllowPrivateNet: false}}
	for _, base := range []string{"http://127.0.0.1:9", "https://10.1.2.3", "http://[::1]/x", "http://169.254.169.254"} {
		if prod.checkProviderBase(gateway.ProviderGemini, base) == "" {
			t.Errorf("%s 应被拒绝", base)
		}
	}
	if prod.checkProviderBase(gateway.ProviderAzure, "http://x.openai.azure.com") == "" || prod.checkProviderBase(gateway.ProviderAzure, "") == "" {
		t.Error("Azure 生产环境必须 https 且必填端点")
	}
	if prod.checkProviderBase(gateway.ProviderAnthropic, "https://api.anthropic.com/v1") != "" || prod.checkProviderBase(gateway.ProviderBedrock, "") != "" {
		t.Error("正常地址 / 空地址（有默认）应通过")
	}
}

func TestProviderModelListingAndChannelTest(t *testing.T) {
	e := newREnv(t)
	var sawKey atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey.Store(r.Header.Get("x-goog-api-key") + r.Header.Get("x-api-key"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1beta/models":
			if r.URL.Query().Get("pageToken") == "" {
				fmt.Fprint(w, `{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}],"nextPageToken":"p2"}`)
			} else {
				fmt.Fprint(w, `{"models":[{"name":"models/gemini-3-pro-preview","supportedGenerationMethods":["generateContent"]}]}`)
			}
		case r.URL.Path == "/v1/models":
			if r.URL.Query().Get("after_id") == "" {
				fmt.Fprint(w, `{"data":[{"id":"claude-a"}],"has_more":true,"last_id":"claude-a"}`)
			} else {
				fmt.Fprint(w, `{"data":[{"id":"claude-b"}],"has_more":false,"last_id":"claude-b"}`)
			}
		case strings.HasSuffix(r.URL.Path, ":streamGenerateContent") && !strings.Contains(r.URL.Path, "no-such"):
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":1}}`+"\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	mk := func(provider, base string) string {
		c, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "c-" + provider, "baseUrl": base, "keys": []string{"secret-key-1"}, "provider": provider})
		if c != 201 {
			t.Fatalf("%s %d %s", provider, c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	g := mk("gemini", srv.URL+"/v1beta")
	c, b := e.call("POST", api5+"/platform/channels/"+g+"/fetch-models", e.tok, nil)
	if c != 200 || !strings.Contains(string(b), "gemini-2.5-flash") || !strings.Contains(string(b), "gemini-3-pro-preview") || strings.Contains(string(b), "embedding-001") {
		t.Fatalf("Gemini 模型列表（翻页、过滤不支持 generateContent 的）：%d %s", c, b)
	}
	if k, _ := sawKey.Load().(string); k != "secret-key-1" {
		t.Fatalf("Gemini 列表应用 x-goog-api-key：%q", k)
	}
	a := mk("anthropic", srv.URL+"/v1")
	c, b = e.call("POST", api5+"/platform/channels/"+a+"/fetch-models", e.tok, nil)
	if c != 200 || !strings.Contains(string(b), "claude-a") || !strings.Contains(string(b), "claude-b") {
		t.Fatalf("Anthropic 模型列表（after_id 翻页）：%d %s", c, b)
	}
	v := mk("vertex", "")
	if c, b = e.call("POST", api5+"/platform/channels/"+v+"/fetch-models", e.tok, nil); c != 502 || !strings.Contains(string(b), "手动") {
		t.Fatalf("Vertex 没有模型列表接口，应说明手动添加：%d %s", c, b)
	}
	// 测试渠道：真的发一次对话
	c, b = e.call("POST", api5+"/platform/channels/"+g+"/test", e.tok, map[string]any{"model": "gemini-2.5-flash"})
	if c != 200 || !strings.Contains(string(b), `"ok":true`) || !strings.Contains(string(b), `"reply":"OK"`) || strings.Contains(string(b), "secret-key-1") {
		t.Fatalf("测试渠道：%d %s", c, b)
	}
	c, b = e.call("POST", api5+"/platform/channels/"+g+"/test", e.tok, map[string]any{"model": "no-such"})
	if c != 200 || !strings.Contains(string(b), `"ok":false`) || strings.Contains(string(b), "secret-key-1") {
		t.Fatalf("测试渠道失败应返回 ok=false 且不含密钥：%d %s", c, b)
	}
}

// 升级路径：已有的 OpenAI 兼容渠道（含以 openai 类型保存的 Vertex Base URL）在新迁移后原样工作。
func TestExistingChannelsUnchangedByProviderColumn(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	var def string
	var n int
	if err := e.s.DB.QueryRow(ctx, `SELECT column_default FROM information_schema.columns WHERE table_name='channels' AND column_name='provider'`).Scan(&def); err != nil || !strings.Contains(def, "openai") {
		t.Fatalf("provider 列应存在且默认 openai：%q %v", def, err)
	}
	// 模拟升级前的旧行：只带旧列
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO channels (name, base_url, keys_enc, priority, weight) VALUES ('legacy-vertex','https://aiplatform.googleapis.com/v1/publishers/google','{}',0,1)`); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM channels WHERE name='legacy-vertex' AND provider='openai' AND upstream_type='openai'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("旧行应落在默认 provider=openai：%d %v", n, err)
	}
}

func TestOpenAIChannelResponsesAPI(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})
	var gotPath atomic.Value
	var gotBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		gotBody.Store(b)
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.output_text.delta\ndata: "+`{"type":"response.output_text.delta","delta":"responses-says-hi"}`+"\n\n")
		fmt.Fprint(w, "event: response.completed\ndata: "+`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":50,"output_tokens":11,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":6}}}}`+"\n\n")
	}))
	defer srv.Close()

	code, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "ch-resp", "baseUrl": srv.URL + "/v1", "keys": []string{"sk-test"},
		"extra": map[string]any{"cfg": map[string]any{"api": "responses"}}})
	if code != 201 {
		t.Fatalf("建渠道：%d %s", code, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	mid := e.model(t, "m-resp", chID, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1})
	e.routes(t, mid, map[string]any{"channelId": chID, "upstreamName": "gpt-6.2-sol"})
	code, out := e.send("m-resp", nil)
	if code != 200 || !strings.Contains(out, "responses-says-hi") {
		t.Fatalf("对话：%d %s", code, out)
	}
	if p, _ := gotPath.Load().(string); p != "/v1/responses" {
		t.Fatalf("应请求 /v1/responses，实际 %q", p)
	}
	body, _ := gotBody.Load().(map[string]any)
	if body["store"] != false || body["model"] != "gpt-6.2-sol" || body["input"] == nil || body["messages"] != nil {
		t.Fatalf("请求体：%v", body)
	}
	var in, outTok, cached int
	if err := e.s.DB.QueryRow(ctx, `SELECT input_tokens, output_tokens, cached_input_tokens FROM usage_records ORDER BY id DESC LIMIT 1`).Scan(&in, &outTok, &cached); err != nil {
		t.Fatal(err)
	}
	if in != 50 || outTok != 11 || cached != 20 {
		t.Fatalf("计量 in=%d out=%d cached=%d，期望 50/11/20", in, outTok, cached)
	}

	// 渠道列表回显 cfg.api，且不含密钥
	code, lb := e.call("GET", api5+"/platform/channels", e.tok, nil)
	if code != 200 || !strings.Contains(string(lb), `"api":"responses"`) || strings.Contains(string(lb), "sk-test") {
		t.Fatalf("渠道列表：%d %s", code, lb)
	}

	// api=chat 的同类渠道仍走 /chat/completions
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		sseChunks(w, `{"choices":[{"delta":{"content":"chat-says-hi"}}]}`, `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer chat.Close()
	code, b = e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "ch-chat", "baseUrl": chat.URL + "/v1", "keys": []string{"sk-test2"},
		"extra": map[string]any{"cfg": map[string]any{"api": "chat"}}})
	if code != 201 {
		t.Fatalf("建渠道：%d %s", code, b)
	}
	ch2 := jsonOf[struct{ ID string }](b).ID
	mid2 := e.model(t, "m-chat", ch2, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1})
	e.routes(t, mid2, map[string]any{"channelId": ch2, "upstreamName": "gpt-6.2-sol"})
	if code, out := e.send("m-chat", nil); code != 200 || !strings.Contains(out, "chat-says-hi") {
		t.Fatalf("chat 渠道：%d %s", code, out)
	}
	if p, _ := gotPath.Load().(string); p != "/v1/chat/completions" {
		t.Fatalf("api=chat 应走 chat/completions，实际 %q", p)
	}
}

func TestChannelCfgAPIValidation(t *testing.T) {
	e := newREnv(t)
	post := func(body map[string]any) int {
		c, _ := e.call("POST", api5+"/platform/channels", e.tok, body)
		return c
	}
	cfg := func(api string) map[string]any { return map[string]any{"cfg": map[string]any{"api": api}} }
	if post(map[string]any{"name": "bad-api", "baseUrl": "https://a.example/v1", "keys": []string{"k"}, "extra": cfg("completions")}) != 400 {
		t.Error("cfg.api 非法取值应 400")
	}
	if post(map[string]any{"name": "gem-api", "keys": []string{"k"}, "provider": "gemini", "extra": cfg("responses")}) != 400 {
		t.Error("gemini 渠道不能设置 cfg.api")
	}
	if post(map[string]any{"name": "ant-api", "keys": []string{"k"}, "provider": "anthropic", "extra": cfg("chat")}) != 400 {
		t.Error("anthropic 渠道不能设置 cfg.api")
	}
	for i, api := range []string{"responses", "chat", "auto", "Responses"} {
		if c := post(map[string]any{"name": fmt.Sprintf("ok-api-%d", i), "baseUrl": "https://a.example/v1", "keys": []string{"k"}, "extra": cfg(api)}); c != 201 {
			t.Errorf("openai 渠道 cfg.api=%q 应可创建：%d", api, c)
		}
	}
	if post(map[string]any{"name": "az-api", "baseUrl": "https://r.openai.azure.com", "keys": []string{"k"}, "provider": "azure", "extra": cfg("responses")}) != 201 {
		t.Error("azure 渠道可设置 cfg.api")
	}
}
