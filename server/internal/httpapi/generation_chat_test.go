package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestGenerationAppendsChatTurn(t *testing.T) {
	m := newMEnv(t)
	chatID := newChat5(m.rEnv.env, m.tok)
	type msg struct {
		ID, Role string
		ParentID *string
		Content  struct {
			Text  string
			Media []mediaMsgRef
		}
	}
	load := func(tok, id string) (title string, msgs []msg) {
		c, b := m.call("GET", api5+"/chats/"+id, tok, nil)
		if c != 200 {
			t.Fatalf("取对话: %d %s", c, b)
		}
		v := jsonOf[struct {
			Title    string
			Messages []msg
		}](b)
		return v.Title, v.Messages
	}
	long := strings.Repeat("字", 50)
	id := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": long, "chatId": chatID})
	m.wait(t, m.tok, id, "succeeded")
	title, msgs := load(m.tok, chatID)
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[0].Content.Text != long || msgs[1].Role != "assistant" ||
		len(msgs[1].Content.Media) != 1 || msgs[1].Content.Media[0].GenerationID != id || msgs[1].Content.Media[0].Kind != "image" ||
		msgs[1].ParentID == nil || *msgs[1].ParentID != msgs[0].ID {
		t.Fatalf("消息: %+v", msgs)
	}
	if title != truncate(long, 30) {
		t.Fatalf("标题应为提示词前 30 字: %q", title)
	}
	// 第二轮：接在后面、不改标题；幂等
	id2 := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "second", "chatId": chatID})
	m.wait(t, m.tok, id2, "succeeded")
	m.s.appendGenerationTurn(context.Background(), chatID, m.uid, id2)
	title2, msgs := load(m.tok, chatID)
	if len(msgs) != 4 || title2 != title || msgs[2].Content.Text != "second" || msgs[3].Content.Media[0].GenerationID != id2 || *msgs[2].ParentID != msgs[1].ID {
		t.Fatalf("第二轮: %q %+v", title2, msgs)
	}
	// 失败的生成同样落一轮（卡片据 /generations/{id} 显示失败）
	badID := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "x", "chatId": chatID})
	m.wait(t, m.tok, badID, "succeeded", "failed")
	if _, msgs = load(m.tok, chatID); len(msgs) != 6 {
		t.Fatalf("第三轮: %d", len(msgs))
	}
	// 不带 chatId：不写消息；他人的对话被拒
	m.wait(t, m.tok, m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "solo"}), "succeeded")
	if _, msgs = load(m.tok, chatID); len(msgs) != 6 {
		t.Fatal("没有 chatId 不应追加消息")
	}
	c, b := m.call("POST", api5+"/auth/register", "", map[string]string{"email": "other@x.com", "password": "password1"})
	if c != 201 {
		t.Fatalf("register: %d %s", c, b)
	}
	other := jsonOf[tokenPair](b).AccessToken
	if c, b := m.create(other, map[string]any{"kind": "image", "model": "img1", "prompt": "p", "chatId": chatID}); c != 404 {
		t.Fatalf("他人对话应 404: %d %s", c, b)
	}
	var n int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE chat_id=$1`, chatID).Scan(&n)
	if n != 6 {
		t.Fatalf("消息数: %d", n)
	}
}
