package httpapi

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 模型 maxOutput 很大（如 gemini-4 约 94 万）时，没指定 maxTokens 不能按它传给上游（OpenRouter 会按 max_tokens 预扣额度而 402）。
func TestDefaultMaxTokensCapped(t *testing.T) {
	mi := &modelInfo{MaxOutput: 940649, ContextWindow: 2000000}
	if got := defaultMaxTokens(mi, "google/gemini-4-argon", nil, 100); got != maxDefaultOut {
		t.Fatalf("超大 maxOutput 应封顶到 %d，得到 %d", maxDefaultOut, got)
	}
	rp := &gateway.ReasoningParam{Param: "thinking_budget", Value: 40000}
	if got := defaultMaxTokens(mi, "x", rp, 100); got != 48192 {
		t.Fatalf("思考预算 40000 应为预算加余量 48192，得到 %d", got)
	}
	rp = &gateway.ReasoningParam{Param: "thinking_budget", Value: 200000}
	if got := defaultMaxTokens(mi, "x", rp, 100); got != maxDefaultOutWithBudget {
		t.Fatalf("预算过大应封顶到 %d，得到 %d", maxDefaultOutWithBudget, got)
	}
	small := &modelInfo{MaxOutput: 8192}
	if got := defaultMaxTokens(small, "x", nil, 100); got != 8192 {
		t.Fatalf("小的 maxOutput 不受影响，得到 %d", got)
	}
	req := &gateway.Request{}
	big := 900000
	applyMaxTokens(req, mi, &big, nil, 100)
	if req.MaxTokens != maxExplicitOut {
		t.Fatalf("显式值也要封顶到 %d，得到 %d", maxExplicitOut, req.MaxTokens)
	}
}

// 上游错误给用户的是友好中文，不含上游原始 JSON、user_id 等信息。
func TestFriendlyUpstreamError(t *testing.T) {
	raw := `{"error":{"message":"This request requires more credits, or fewer max_tokens. You requested up to 940649 tokens, but can only afford 846858.","code":402,"metadata":{"user_id":"user_secret123"}}}`
	for _, st := range []int{402, 401, 403, 404, 429, 413, 500, 502, 400} {
		msg := friendlyUpstreamError(&gateway.UpstreamError{Status: st, Body: raw}, "gemini-4-argon", "OpenRouter")
		if msg == "" || strings.Contains(msg, "user_secret123") || strings.Contains(msg, "{") || strings.Contains(msg, "max_tokens") {
			t.Fatalf("状态 %d 的提示不应含上游原文: %q", st, msg)
		}
	}
	if m := friendlyUpstreamError(&gateway.UpstreamError{Status: 402, Body: raw}, "m", "c"); !strings.Contains(m, "额度不足") {
		t.Fatalf("402 应提示额度不足: %q", m)
	}
	if friendlyUpstreamError(nil, "m", "c") != "" {
		t.Fatal("nil 应返回空")
	}
	if m := friendlyUpstreamError(errors.New("连接超时"), "m", "c"); m != "连接超时" {
		t.Fatalf("网络类错误原样返回: %q", m)
	}
	// url.Error 与包含 API 端点的错误绝不向普通用户泄露任何 URL 或域名
	uErr := &url.Error{Op: "Post", URL: "https://api.example.com/v1/chat/completions", Err: context.DeadlineExceeded}
	for _, msg := range []string{
		friendlyUpstreamError(uErr, "gemini-3-pro-image", "acme Gemini"),
		userError(uErr),
		userError(&gateway.UpstreamError{Status: 502, Body: `upstream error from https://supplier.example.com/v1/images: bad gateway`}),
		userError(errors.New(`Post "https://openrouter.ai/api/v1/chat/completions": dial tcp 1.2.3.4:443: i/o timeout`)),
	} {
		if strings.Contains(msg, "acme") || strings.Contains(msg, "supplier") || strings.Contains(msg, "openrouter") || strings.Contains(msg, "http") || strings.Contains(msg, "1.2.3.4") {
			t.Fatalf("用户报错不应泄露 API 端点或地址: %q", msg)
		}
	}
	// 安全提示仍可读
	if got := userError(permanent("上游没有返回图片（模型可能拒绝了该提示词）")); !strings.Contains(got, "没有返回图片") {
		t.Fatalf("安全拒画提示被误杀: %q", got)
	}
}
