package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestArtifactsList(t *testing.T) {
	e, _ := newEnv(t)
	api := "/api/v1"
	_, b := e.call("POST", api+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	tok := jsonOf[tokenPair](b).AccessToken
	chat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/chats", tok, map[string]any{}))).ID
	tmp := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/chats", tok, map[string]any{"isTemporary": true}))).ID
	ctx := context.Background()
	ins := func(chatID, text string) {
		_, err := e.s.DB.Exec(ctx, `INSERT INTO messages (chat_id, role, content, status) VALUES ($1,'assistant',jsonb_build_object('text',$2::text),'done')`, chatID, text)
		if err != nil {
			t.Fatal(err)
		}
	}
	ins(chat, `好的 <artifact identifier="page" type="html" title="旧版">v1</artifact>`)
	ins(chat, `更新 <artifact identifier="page" type="html" title="新版">v2</artifact> 和 <artifact identifier="note" type="markdown" title="笔记"># 标题</artifact>`)
	ins(tmp, `<artifact identifier="secret" type="html" title="临时">x</artifact>`)
	ins(chat, `没有产物的普通回复`)

	got := jsonOf[struct {
		Data []struct{ Identifier, Title, Type, Content string }
	}](mustBody(e.call("GET", api+"/artifacts", tok, nil)))
	if len(got.Data) != 2 {
		t.Fatalf("同一对话同一标识只取最新版本，且排除临时对话：%+v", got.Data)
	}
	var titles []string
	for _, a := range got.Data {
		titles = append(titles, a.Title+":"+a.Content)
	}
	joined := strings.Join(titles, "|")
	if !strings.Contains(joined, "新版:v2") || strings.Contains(joined, "旧版") || !strings.Contains(joined, "笔记:# 标题") {
		t.Fatalf("内容不对: %s", joined)
	}
	// 别人看不到
	e.call("PUT", api+"/platform/settings/registration", tok, "open")
	other := jsonOf[tokenPair](mustBody(e.call("POST", api+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"}))).AccessToken
	if o := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api+"/artifacts", other, nil))); len(o.Data) != 0 {
		t.Fatalf("他人不应看到: %+v", o)
	}
}
