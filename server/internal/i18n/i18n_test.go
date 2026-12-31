package i18n

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTranslate(t *testing.T) {
	for in, want := range map[string]string{
		"对话不存在": "Chat not found",
		"当前套餐最多同时进行 3 个生成，请等待进行中的回复结束": "Your plan allows 3 concurrent generations; wait for a running reply to finish",
		"发送失败：邮件头含非法字符":                "Send failed: The mail header contains illegal characters",
		"something else": "something else",
		"数据库里没有这句话":      "数据库里没有这句话",
	} {
		if got := Translate(in); got != want {
			t.Errorf("Translate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMiddleware(t *testing.T) {
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(For(w, "对话不存在")))
	}))
	for header, want := range map[string]string{
		"": "对话不存在", "zh-CN,zh;q=0.9,en;q=0.8": "对话不存在",
		"en;q=0.5, zh-CN;q=0.9": "对话不存在",
		"zh-TW,zh;q=0.9": "对话不存在",
		"en": "Chat not found", "en-US,en;q=0.9": "Chat not found",
		"zh-CN;q=0.4, ja-JP;q=0.9": "Chat not found",
		"fr-FR": "Chat not found", "ko-KR": "Chat not found",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Language", header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Body.String(); got != want {
			t.Errorf("Accept-Language %q: %q, want %q", header, got, want)
		}
	}
}
