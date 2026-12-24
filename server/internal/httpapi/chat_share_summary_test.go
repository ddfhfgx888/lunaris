package httpapi

import (
	"strings"
	"testing"
)

func TestChatShareRedactDeterministic(t *testing.T) {
	in := "联系我 alice@company.com 或 13812345678，内网 192.168.10.22，密钥 sk-proj-abcDEF1234567890xyz，password=SuperSecret123"
	out, counts := redactDeterministic(in)
	for _, leak := range []string{"alice@company.com", "13812345678", "192.168.10.22", "sk-proj-abcDEF1234567890xyz", "SuperSecret123"} {
		if strings.Contains(out, leak) {
			t.Fatalf("still contains sensitive value %q in %q", leak, out)
		}
	}
	if counts["邮箱地址"] != 1 || counts["手机号"] != 1 || counts["内网地址"] != 1 || counts["密钥/令牌"] != 1 || counts["密码/密钥配置"] != 1 {
		t.Fatalf("unexpected finding counts: %+v", counts)
	}
}

func TestChatSummaryParsing(t *testing.T) {
	raw := "```json\n{\"overview\":\"完成了图片比例修复\",\"keyPoints\":[\"原图高清加载\",\"瀑布流布局\"],\"decisions\":[\"升级缩略图至 1024px\"],\"actionItems\":[\"发布 0.2.30\"],\"topics\":[\"图片\",\"性能\"]}\n```"
	d := parseChatSummaryOutput(raw)
	if d.Overview != "完成了图片比例修复" || len(d.KeyPoints) != 2 || len(d.Decisions) != 1 || len(d.ActionItems) != 1 || len(d.Topics) != 2 {
		t.Fatalf("unexpected parsed summary: %+v", d)
	}
	fallback := parseChatSummaryOutput("这是一段纯文本摘要。")
	if fallback.Overview != "这是一段纯文本摘要。" {
		t.Fatalf("unexpected fallback: %+v", fallback)
	}
}

func TestMediaClientAutoSwitchesOpenRouterAdapter(t *testing.T) {
	s := &Server{}
	cfg := &mediaCfg{Adapter: adapterGeminiNative}
	orClient := s.mediaClientFor(routeCand{BaseURL: "https://openrouter.ai/api/v1", Upstream: "google/gemini-nano-banana-3"}, "k", cfg)
	if orClient.cfg.Adapter != adapterChatModal {
		t.Fatalf("expected chat_modalities for OpenRouter, got %q", orClient.cfg.Adapter)
	}
	if cfg.Adapter != adapterGeminiNative {
		t.Fatalf("original cfg mutated: %q", cfg.Adapter)
	}
	naClient := s.mediaClientFor(routeCand{BaseURL: "https://newapi.example.com/v1", Upstream: "gemini-nano-banana-2.1", UpstreamType: "newapi"}, "k", cfg)
	if naClient.cfg.Adapter != adapterGeminiNative {
		t.Fatalf("expected gemini_native for New API, got %q", naClient.cfg.Adapter)
	}
	proxyClient := s.mediaClientFor(routeCand{BaseURL: "https://api.example.com/v1", Upstream: "gemini-3-pro-image", UpstreamType: "openai"}, "k", cfg)
	if proxyClient.cfg.Adapter != adapterChatModal {
		t.Fatalf("expected chat_modalities for OpenAI proxy, got %q", proxyClient.cfg.Adapter)
	}
	vertexClient := s.mediaClientFor(routeCand{BaseURL: "https://aiplatform.googleapis.com/v1/publishers/google", Upstream: "gemini-3-pro-image", UpstreamType: "openai"}, "k", cfg)
	if vertexClient.cfg.Adapter != adapterGeminiNative {
		t.Fatalf("expected gemini_native for Google Vertex AI, got %q", vertexClient.cfg.Adapter)
	}
}

func TestExtractChatImageRefs(t *testing.T) {
	b64 := "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQEBLAEsAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0a"
	refs := extractChatImageRefs("![image](" + b64 + ")")
	if len(refs) != 1 || refs[0] != b64 {
		t.Fatalf("expected markdown data url extracted, got %v", refs)
	}
	urls := extractChatImageRefs("Here you go: ![pic](https://cdn.example.com/a.png)")
	if len(urls) != 1 || urls[0] != "https://cdn.example.com/a.png" {
		t.Fatalf("expected markdown https url extracted, got %v", urls)
	}
}

func TestNanoBanana3PresetMatches(t *testing.T) {
	p := builtinPresets().match(normalizeModelName("google/gemini-nano-banana-3"))
	if p == nil || p.Kind != "image_gen" || p.ID != "gemini-nano-banana-3" {
		t.Fatalf("expected gemini-nano-banana-3 image_gen preset, got %+v", p)
	}
	mc := inferMedia("image", "google/gemini-nano-banana-3", true)
	if mc == nil || mc.Adapter != adapterGeminiNative || !mc.SupportsRefImages {
		t.Fatalf("unexpected inferred media config for nano banana 3: %+v", mc)
	}
}
