package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

func TestSavedErrorFollowsUILanguage(t *testing.T) {
	saved := json.RawMessage(`{"error":"服务器中途重启，回答没有完成，请重新生成","text":"半句"}`)
	read := func(lang, status string) (out struct{ Error, Text string }) {
		w := httptest.NewRecorder()
		if lang == "en" {
			w.Header().Set("Content-Language", "en")
		}
		_ = json.Unmarshal(localContentError(w, status, saved), &out)
		return
	}
	if got := read("zh", "error"); got.Error != interruptedText || got.Text != "半句" {
		t.Fatalf("中文界面应原样返回：%+v", got)
	}
	if got := read("en", "error"); got.Error != i18n.Translate(interruptedText) || got.Error == interruptedText || got.Text != "半句" {
		t.Fatalf("英文界面应翻译出错原因并保留正文：%+v", got)
	}
	for _, r := range redactRules {
		if i18n.Translate(r.category) == r.category {
			t.Errorf("脱敏类别没有英文：%s", r.category)
		}
	}
}
