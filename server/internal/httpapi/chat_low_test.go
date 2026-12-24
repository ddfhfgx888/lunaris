package httpapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

// 标题模型很慢时，回复照常结束，标题稍后补上；用户期间改过的名字不会被覆盖。
func TestSlowTitleDoesNotHoldReply(t *testing.T) {
	e, _, tok, up := titleSetup(t)
	e.s.TitleFollowChatModel = true
	old := titleWait
	titleWait = 100 * time.Millisecond
	t.Cleanup(func() { titleWait = old })
	gate := make(chan struct{})
	up.reply = func(int, map[string]any) (int, []string) {
		<-gate
		return 200, []string{`{"choices":[{"delta":{"content":"周末出游计划"}}]}`}
	}
	a, b := newChat5(e, tok), newChat5(e, tok)
	for _, id := range []string{a, b} {
		out := e.streamChat(tok, id, map[string]any{"text": "周末去哪里玩比较好", "model": "demo"}, nil)
		if !strings.Contains(out, `"titlePending":true`) || chatTitle(t, e, id) != "周末去哪里玩比较好" {
			t.Fatalf("应先用首句作标题：%q", chatTitle(t, e, id))
		}
	}
	if c, _ := e.call("PATCH", api5+"/chats/"+b, tok, map[string]any{"title": "我的名字"}); c >= 300 {
		t.Fatal(c)
	}
	close(gate)
	waitFor(t, "标题补上", func() bool { return chatTitle(t, e, a) == "周末出游计划" })
	time.Sleep(300 * time.Millisecond)
	if got := chatTitle(t, e, b); got != "我的名字" {
		t.Errorf("不应覆盖用户改的名字：%q", got)
	}
}

// 聊天附件里的 PDF / Office 能读出文字；读不出时说明原因；超大文件返回明确的 413。
func TestChatDocumentUploads(t *testing.T) {
	e, _, tok := m5Setup(t)
	type up struct {
		ID, Note string
		Readable bool
	}
	c, b := e.upload(api5+"/files", tok, "手册.pdf", "application/pdf", testPDF("火箭点火前要三人确认。"))
	f := jsonOf[up](b)
	if c != 201 || !f.Readable || f.Note != "" {
		t.Fatalf("PDF：%d %s", c, b)
	}
	var text string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT text_content FROM files WHERE id=$1`, f.ID).Scan(&text)
	if !strings.Contains(text, "火箭点火前要三人确认") {
		t.Fatalf("没有存下文字：%q", text)
	}
	c, b = e.upload(api5+"/files", tok, "a.docx", "", zipOf(t, zf{name: "word/document.xml", body: `<w:document xmlns:w="w"><w:p><w:r><w:t>第一段</w:t></w:r></w:p></w:document>`}))
	if f = jsonOf[up](b); c != 201 || !f.Readable {
		t.Errorf("Word：%d %s", c, b)
	}
	c, b = e.upload(api5+"/files", tok, "扫描.pdf", "application/pdf", testPDF(""))
	if f = jsonOf[up](b); c != 201 || f.Readable || !strings.Contains(f.Note, "扫描件") {
		t.Errorf("扫描件应说明原因：%d %s", c, b)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	pw, _ := mw.CreateFormFile("file", "big.bin")
	_, _ = pw.Write(make([]byte, 40<<20))
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/files", &buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("应收到回应而不是断开：%v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 413 {
		t.Errorf("超大文件：%d", res.StatusCode)
	}
}

// 给模型的指引不显示给用户。
func TestImageErrHintOnlyForModel(t *testing.T) {
	err := friendlyImageErr(&genErr{Body: map[string]any{"code": "plan.image_quota", "message": "今天的图片额度已用完"}})
	if err.Error() != "今天的图片额度已用完" || !strings.Contains(modelErrText(err), "如实告诉用户") {
		t.Errorf("%q / %q", err.Error(), modelErrText(err))
	}
}
