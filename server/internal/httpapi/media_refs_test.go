package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// refChatUp：第一轮总是调用 generate_image（参数由 args 决定），之后回复文字；记录 tool 结果。
type refChatUp struct {
	mu   sync.Mutex
	args string
	tool []string
	srv  *httptest.Server
}

func newRefChatUp(t *testing.T) *refChatUp {
	u := &refChatUp{args: `{"prompt":"把这只猫画成水彩风格"}`}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasTool := false
		for _, mm := range body["messages"].([]any) {
			if m := mm.(map[string]any); m["role"] == "tool" {
				hasTool = true
				u.mu.Lock()
				u.tool = append(u.tool, fmt.Sprint(m["content"]))
				u.mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		if !hasTool && contains(toolNamesOf(body), "generate_image") {
			u.mu.Lock()
			args := u.args
			u.mu.Unlock()
			send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_img","function":{"name":"generate_image","arguments":%q}}]}}]}`, args))
		} else {
			send(`{"choices":[{"delta":{"content":"好了"}}]}`)
		}
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *refChatUp) lastTool() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.tool) == 0 {
		return ""
	}
	return u.tool[len(u.tool)-1]
}

func lastGenRefs(t *testing.T, m *mEnv) (string, []string) {
	var model string
	var refs []string
	if err := m.s.DB.QueryRow(t.Context(), `SELECT model_slug, reference_file_ids::text[] FROM generations ORDER BY created_at DESC LIMIT 1`).Scan(&model, &refs); err != nil {
		t.Fatal(err)
	}
	return model, refs
}

// 聊天里自动生图：本条消息附带的图片默认作为参考图；模型不支持参考图时改为纯文字生成并在工具结果里说明；use_attachments=false 不带。
func TestImageToolUsesAttachments(t *testing.T) {
	m := newMEnv(t)
	cu := newRefChatUp(t)
	chCh := m.channel(t, "chat-up", cu.srv.URL)
	m.model(t, "chat1", chCh, map[string]any{"capabilities": []string{"vision"}})
	m.model(t, "imgnoref", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": map[string]any{"adapter": "openai_images", "extra": map[string]any{"responseFormat": "b64_json"}}, "displayName": "No Ref"})
	f1 := m.uploadPNG(t, m.tok)
	send := func(body map[string]any) string {
		chat := newChat5(m.env, m.tok)
		body["model"] = "chat1"
		c, b := m.call("POST", api5+"/chats/"+chat+"/messages", m.tok, body)
		if c != 200 {
			t.Fatalf("发送: %d %s", c, b)
		}
		m.s.waitGenerations()
		return string(b)
	}

	// 1) 支持参考图的默认模型 img1：附件作为参考图走 /images/edits
	edits := m.up.count("POST", "/good/images/edits")
	send(map[string]any{"text": "把这只猫画成水彩", "fileIds": []string{f1}, "tools": []string{"generate_image"}})
	if model, refs := lastGenRefs(t, m); model != "img1" || len(refs) != 1 || refs[0] != f1 {
		t.Fatalf("应带上附件作为参考图: %s %v", model, refs)
	}
	if m.up.count("POST", "/good/images/edits") != edits+1 {
		t.Fatal("带参考图应调用 /images/edits")
	}
	if tr := cu.lastTool(); !strings.Contains(tr, `"referenceImages":1`) {
		t.Fatalf("工具结果应说明用了 1 张参考图: %s", tr)
	}

	// 2) 不支持参考图的模型：改为纯文字生成，工具结果里告知并建议换用支持的模型
	gens := m.up.count("POST", "/good/images/generations")
	send(map[string]any{"text": "把这只猫画成水彩", "fileIds": []string{f1}, "tools": []string{"generate_image"}, "imageModel": "imgnoref"})
	if model, refs := lastGenRefs(t, m); model != "imgnoref" || len(refs) != 0 {
		t.Fatalf("不支持参考图时不带参考图: %s %v", model, refs)
	}
	if m.up.count("POST", "/good/images/generations") != gens+1 {
		t.Fatal("应改走 /images/generations")
	}
	if tr := cu.lastTool(); !strings.Contains(tr, "不支持参考图") || !strings.Contains(tr, "Image One") {
		t.Fatalf("工具结果应告知不支持并建议 Image One: %s", tr)
	}

	// 3) use_attachments=false：不带附件；reference_file_ids 显式给出的仍然使用
	cu.mu.Lock()
	cu.args = `{"prompt":"画一只新的狗","use_attachments":false}`
	cu.mu.Unlock()
	send(map[string]any{"text": "另外画一只狗", "fileIds": []string{f1}, "tools": []string{"generate_image"}})
	if _, refs := lastGenRefs(t, m); len(refs) != 0 {
		t.Fatalf("use_attachments=false 不应带参考图: %v", refs)
	}
	f2 := m.uploadPNG(t, m.tok)
	cu.mu.Lock()
	cu.args = fmt.Sprintf(`{"prompt":"参考之前那张","use_attachments":false,"reference_file_ids":[%q]}`, f2)
	cu.mu.Unlock()
	send(map[string]any{"text": "参考我之前发的图", "tools": []string{"generate_image"}})
	if _, refs := lastGenRefs(t, m); len(refs) != 1 || refs[0] != f2 {
		t.Fatalf("reference_file_ids 应生效: %v", refs)
	}

	// 4) 超过 maxRefImages（img1 为 2）：只取前 2 张并说明
	f3 := m.uploadPNG(t, m.tok)
	cu.mu.Lock()
	cu.args = `{"prompt":"融合三张图"}`
	cu.mu.Unlock()
	send(map[string]any{"text": "融合", "fileIds": []string{f1, f2, f3}, "tools": []string{"generate_image"}})
	if _, refs := lastGenRefs(t, m); len(refs) != 2 || refs[0] != f1 || refs[1] != f2 {
		t.Fatalf("应只取前 2 张: %v", refs)
	}
	if tr := cu.lastTool(); !strings.Contains(tr, "最多支持 2 张") {
		t.Fatalf("应说明张数上限: %s", tr)
	}
}
