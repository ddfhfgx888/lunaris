package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"strings"
	"testing"
)

func TestCleanRelPath(t *testing.T) {
	for in, want := range map[string]string{
		"src/a/b.go": "src/a/b.go", "a\\b\\c.txt": "a/b/c.txt", "./x/y.md": "x/y.md",
		"": "", "/etc/passwd": "", "../x": "", "a/../../x": "", "a//b": "a/b", "..": "",
	} {
		if got := cleanRelPath(in); got != want {
			t.Errorf("cleanRelPath(%q) = %q，想要 %q", in, got, want)
		}
	}
}

func TestProjectPage(t *testing.T) {
	e, _, tok := m5Setup(t)
	code, b := e.call("POST", api5+"/projects", tok, map[string]any{"name": "站点"})
	if code != 201 {
		t.Fatalf("建项目: %d %s", code, b)
	}
	pid := jsonOf[struct{ ID string }](b).ID

	// 带相对路径的项目文件：保留目录结构；非法路径退回普通文件名
	up := func(name, rel string) string {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		pw, _ := mw.CreateFormFile("file", name)
		_, _ = pw.Write([]byte("hello"))
		if rel != "" {
			_ = mw.WriteField("path", rel)
		}
		mw.Close()
		c, body := e.raw("POST", api5+"/projects/"+pid+"/files", tok, &buf, mw.FormDataContentType())
		if c != 201 {
			t.Fatalf("上传: %d %s", c, body)
		}
		return jsonOf[struct{ Name string }](body).Name
	}
	if n := up("main.go", "src/app/main.go"); n != "src/app/main.go" {
		t.Fatalf("相对路径应保留，得到 %q", n)
	}
	if n := up("evil.txt", "../../evil.txt"); n != "evil.txt" {
		t.Fatalf("非法路径应退回文件名，得到 %q", n)
	}

	// 项目里的对话：列表可按项目过滤，项目列表带对话数
	c1 := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{"projectId": pid}))).ID
	_ = jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{})))
	list := string(mustBody(e.call("GET", api5+"/chats?projectId="+pid, tok, nil)))
	if !strings.Contains(list, c1) || strings.Count(list, `"id"`) != 1 {
		t.Fatalf("按项目过滤的对话列表不对: %s", list)
	}
	pl := string(mustBody(e.call("GET", api5+"/projects", tok, nil)))
	if !strings.Contains(pl, `"chatCount":1`) || !strings.Contains(pl, `"fileCount":2`) {
		t.Fatalf("项目列表缺少对话数/文件数: %s", pl)
	}
}

// 没有必填参数的工具，schema 里的 required 必须是 []，不能是 null（DeepSeek 等上游会 400）。
func TestObjSchemaRequiredNeverNull(t *testing.T) {
	b, _ := json.Marshal(objSchema(map[string]any{}))
	if !strings.Contains(string(b), `"required":[]`) {
		t.Fatalf("required 应为空数组: %s", b)
	}
}
