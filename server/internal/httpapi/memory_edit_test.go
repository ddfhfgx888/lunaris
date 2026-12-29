package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestMemoryEditIsolation(t *testing.T) {
	e := tSetup(t)
	tok, id := e.user(t, "memtest@x.com")
	other, _ := e.user(t, "memother@x.com")
	path := api5 + "/memories"
	c, b := e.call("POST", path, tok, map[string]string{"content": "喜欢咖啡"})
	if c != 201 {
		t.Fatal(c)
	}
	m := jsonOf[map[string]string](b)["id"]
	if c, _ := e.call("PATCH", path+"/"+m, other, map[string]string{"content": "修改"}); c != 404 {
		t.Fatal(c)
	}
	if c, _ := e.call("PATCH", path+"/"+m, tok, map[string]string{"content": strings.Repeat("字", 501)}); c != 400 {
		t.Fatal(c)
	}
	ctx := context.Background()
	env := &toolEnv{s: e.s, userID: id}
	args := []byte(`{"previous":"喜欢咖啡","content":"喜欢红茶"}`)
	if msg, err := memorySaveTool.run(ctx, env, args); err != nil || msg != "已更新记忆。[memory_id="+m+"]" {
		t.Fatal(msg, err)
	}
	if msg, err := memorySaveTool.run(ctx, env, args); err != nil || msg != "没有唯一匹配的旧记忆，未修改。请让用户在记忆设置中确认。" {
		t.Fatal("stale edit", msg, err)
	}
	var count int
	if err := e.s.DB.QueryRow(ctx, "SELECT count(*) FROM memories WHERE user_id=$1 AND content='喜欢红茶' AND edited_at IS NOT NULL", id).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
