package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func shareChat(t *testing.T, e *env, tok string) string {
	t.Helper()
	id := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	var leaf string
	if err := e.s.DB.QueryRow(context.Background(), `INSERT INTO messages (chat_id,role,content) VALUES ($1,'user','{"text":"hi"}') RETURNING id`, id).Scan(&leaf); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE chats SET current_leaf_id=$2 WHERE id=$1`, id, leaf); err != nil {
		t.Fatal(err)
	}
	return id
}

// 标为“已脱敏”的分享里不能有密钥、手机号；没标的按用户选的原文保存。
func TestRedactedShareHidesKnownSecrets(t *testing.T) {
	e, _, tok := m5Setup(t)
	chat := shareChat(t, e, tok)
	const raw = "电话 13812345678，password=SuperSecret123，[姓名A] 已处理"
	for _, redacted := range []bool{true, false} {
		c, b := e.call("POST", api5+"/chats/"+chat+"/shares", tok, map[string]any{"title": "我的号码 13812345678", "redacted": redacted, "items": []any{map[string]any{"role": "user", "text": raw}}})
		if c != 201 {
			t.Fatalf("%d %s", c, b)
		}
		if hidden := !strings.Contains(jsonOf[struct{ Title string }](b).Title, "13812345678"); hidden != redacted {
			t.Errorf("redacted=%v 标题 %s", redacted, b)
		}
		var msgs []byte
		if err := e.s.DB.QueryRow(context.Background(), `SELECT messages FROM chat_shares WHERE token=$1`, jsonOf[struct{ Token string }](b).Token).Scan(&msgs); err != nil {
			t.Fatal(err)
		}
		var saved []shareMsgItem
		_ = json.Unmarshal(msgs, &saved)
		leaked := strings.Contains(saved[0].Text, "13812345678") || strings.Contains(saved[0].Text, "SuperSecret123")
		if leaked == redacted {
			t.Errorf("redacted=%v 保存为 %q", redacted, saved[0].Text)
		}
		again, _ := redactDeterministic(saved[0].Text)
		if redacted && (again != saved[0].Text || !strings.Contains(again, "[姓名A] 已处理")) {
			t.Errorf("重复处理改变了内容: %q → %q", saved[0].Text, again)
		}
	}
}

// 脱敏不能截短内容、也不能漏掉后面的消息：上限与创建分享一致。
func TestRedactKeepsLongMessagesAndAllItems(t *testing.T) {
	e, _, tok := m5Setup(t)
	chat := shareChat(t, e, tok)
	long := strings.Repeat("长", 20000) + "结尾"
	items := []any{map[string]any{"id": "0", "role": "user", "text": long}}
	for range 149 {
		items = append(items, map[string]any{"id": "x", "role": "user", "text": "13812345678"})
	}
	c, b := e.call("POST", api5+"/chats/"+chat+"/share/redact", tok, map[string]any{"items": items})
	if c != 200 {
		t.Fatalf("%d %.200s", c, b)
	}
	got := jsonOf[struct {
		Items  []shareMsgItem
		Method string
	}](b)
	if len(got.Items) != 150 || got.Items[0].Text != long || strings.Contains(got.Items[149].Text, "138") || got.Method != "rules" {
		t.Errorf("条数 %d，首条长度 %d，末条 %q，方式 %q", len(got.Items), len(got.Items[0].Text), got.Items[len(got.Items)-1].Text, got.Method)
	}
}
