package gateway

import "testing"

func TestParseUsageCacheFields(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want Usage
	}{
		{"普通", `{"prompt_tokens":10,"completion_tokens":5}`, Usage{Input: 10, Output: 5}},
		{"OpenAI cached_tokens", `{"prompt_tokens":1000,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":600}}`, Usage{Input: 1000, Output: 50, CachedInput: 600}},
		{"DeepSeek 命中与未命中", `{"prompt_tokens":1000,"completion_tokens":50,"prompt_cache_hit_tokens":700,"prompt_cache_miss_tokens":300}`, Usage{Input: 1000, Output: 50, CachedInput: 700}},
		{"DeepSeek 只给命中/未命中", `{"completion_tokens":5,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":30}`, Usage{Input: 100, Output: 5, CachedInput: 70}},
		{"Anthropic 风格（input 不含缓存）", `{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":400,"cache_creation_input_tokens":50}`, Usage{Input: 550, Output: 7, CachedInput: 400, CacheWrite: 50}},
		{"缓存写入在 details 里", `{"prompt_tokens":500,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":100,"cache_creation_input_tokens":200}}`, Usage{Input: 500, Output: 7, CachedInput: 100, CacheWrite: 200}},
	}
	for _, c := range cases {
		got := ParseUsage([]byte(c.raw))
		if got == nil || *got != c.want {
			t.Errorf("%s: 得到 %+v，期望 %+v", c.name, got, c.want)
		}
	}
	if ParseUsage(nil) != nil || ParseUsage([]byte("not json")) != nil {
		t.Error("无效输入应返回 nil")
	}
	ev, _, ok := parseChunk(`{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":1,"prompt_cache_hit_tokens":4,"prompt_cache_miss_tokens":5}}`)
	if !ok || ev.Usage == nil || ev.Usage.CachedInput != 4 || ev.Usage.Input != 9 {
		t.Errorf("流式分片的用量解析不对: %+v", ev.Usage)
	}
}
