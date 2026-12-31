package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// exportEnv 准备一个已注册沙箱节点的环境，返回工具上下文（捕获 SSE 事件）与事件列表。
func exportEnv(t *testing.T) (*env, string, *fakeRT, *toolEnv, *[]map[string]any) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{files: map[string]string{}}
	e.codeSandbox(t, tok, rt)
	var uid, org string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE email='a@x.com'`).Scan(&uid)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM organizations LIMIT 1`).Scan(&org)
	var mu sync.Mutex
	events := &[]map[string]any{}
	env := &toolEnv{s: e.s, userID: uid, orgID: org, emit: func(ev string, v any) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		m["_event"] = ev
		*events = append(*events, m)
	}}
	return e, tok, rt, env, events
}

func runExport(env *toolEnv, args string) (string, error) {
	return env.s.sandboxTools()["sandbox_export_file"].run(context.Background(), env, json.RawMessage(args))
}

func TestSandboxExportFile(t *testing.T) {
	e, tok, rt, env, events := exportEnv(t)
	rt.mu.Lock()
	rt.files["/workspace/out/report.txt"] = "hello report"
	rt.files["/workspace/out/sub/data.csv"] = "a,b\n1,2"
	rt.files["/workspace/out/.env"] = "SECRET=1"
	rt.files["/workspace/out/page.html"] = "<h1>hi</h1>"
	rt.files["/workspace/.ssh/id_rsa"] = "KEY"
	rt.files["/workspace/out/id_ed25519"] = "KEY"
	rt.mu.Unlock()

	// ---- 单个文件：进 files 表、发 file.created、结果不含沙箱路径 ----
	msg, err := runExport(env, `{"path":"out/report.txt"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "report.txt") || strings.Contains(msg, "/workspace") || !strings.Contains(msg, "附件") {
		t.Fatalf("给模型的结果应只含下载名与大小: %q", msg)
	}
	if len(env.files) != 1 || len(*events) != 1 {
		t.Fatalf("应记录 1 个文件并发 1 个事件: %+v %+v", env.files, *events)
	}
	ev := (*events)[0]
	f := env.files[0]
	if ev["_event"] != "file.created" || ev["id"] != f.ID || ev["name"] != "report.txt" || ev["size"] != float64(12) || ev["mime"] != "text/plain" || ev["kind"] != "file" || ev["url"] != "/api/v1/files/"+f.ID {
		t.Fatalf("file.created 事件格式: %+v", ev)
	}
	var owner, name string
	var size int
	if err := e.s.DB.QueryRow(context.Background(), `SELECT owner_id::text, name, size FROM files WHERE id=$1`, f.ID).Scan(&owner, &name, &size); err != nil || owner != env.userID || name != "report.txt" || size != 12 {
		t.Fatalf("files 表: %v %s %s %d", err, owner, name, size)
	}
	if c, b := e.call("GET", api5+"/files/"+f.ID, tok, nil); c != 200 || string(b) != "hello report" {
		t.Fatalf("GET /files/{id}: %d %q", c, b)
	}
	// 他人不能下载
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	c, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	if c != 201 {
		t.Fatal("register", c, string(b))
	}
	tok2 := jsonOf[tokenPair](b).AccessToken
	if c, _ := e.call("GET", api5+"/files/"+f.ID, tok2, nil); c != 404 {
		t.Fatalf("他人下载应 404: %d", c)
	}

	// ---- 自定义下载名的消毒 ----
	if _, err := runExport(env, `{"path":"/workspace/out/report.txt","name":"../../etc/passwd"}`); err != nil {
		t.Fatal(err)
	}
	if n := env.files[len(env.files)-1].Name; n != "passwd" {
		t.Fatalf("下载名应只取最后一段: %q", n)
	}
	if _, err := runExport(env, `{"path":"out/report.txt","name":"..\\..\\a<b>.txt"}`); err != nil || env.files[len(env.files)-1].Name != "a_b_.txt" {
		t.Fatalf("下载名消毒: %v %q", err, env.files[len(env.files)-1].Name)
	}

	// ---- 目录：自动打包为 zip，跳过凭据类文件 ----
	msg, err = runExport(env, `{"path":"out","name":"结果"}`)
	if err != nil {
		t.Fatal(err)
	}
	z := env.files[len(env.files)-1]
	if z.Name != "结果.zip" || z.Kind != "folder" || z.Mime != "application/zip" || !strings.Contains(msg, "打包") || strings.Contains(msg, "/workspace") {
		t.Fatalf("目录导出: %+v %q", z, msg)
	}
	_, zb := e.call("GET", api5+"/files/"+z.ID, tok, nil)
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		t.Fatalf("应是合法 zip: %v", err)
	}
	got := map[string]string{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		d, _ := io.ReadAll(rc)
		rc.Close()
		got[zf.Name] = string(d)
	}
	if got["out/report.txt"] != "hello report" || got["out/sub/data.csv"] != "a,b\n1,2" || got["out/.env"] != "" || got["out/id_ed25519"] != "" {
		t.Fatalf("zip 内容: %v", got)
	}
	for k := range rt.files {
		if strings.Contains(k, "/.run/export-") {
			t.Fatalf("临时 zip 应被删除: %s", k)
		}
	}
	// 打包脚本报告超限：给出明确提示
	rt.mu.Lock()
	rt.zipOut = `{"error": "too_many", "entries": 5001}`
	rt.mu.Unlock()
	if _, err := runExport(env, `{"path":"out"}`); err == nil || !strings.Contains(err.Error(), "5000") {
		t.Fatalf("条目超限: %v", err)
	}
	rt.mu.Lock()
	rt.zipOut = ""
	rt.mu.Unlock()

	// ---- 路径穿越、黑名单、符号链接逃逸 ----
	rt.mu.Lock()
	rt.links = map[string]string{"/workspace/link": "/etc/shadow", "/workspace/keylink": "/workspace/.ssh/id_rsa"}
	rt.mu.Unlock()
	n0 := len(env.files)
	for _, bad := range []string{`../etc/passwd`, `/etc/passwd`, `/workspace/../etc/passwd`, `.ssh/id_rsa`, `/workspace/.ssh`, `out/.env`, `out/id_ed25519`,
		`/workspace/.git-credentials`, `.config/gh/hosts.yml`, `link`, `keylink`, "out/a\nb", `out/nope.txt`, ``} {
		args, _ := json.Marshal(map[string]string{"path": bad})
		if msg, err := runExport(env, string(args)); err == nil {
			t.Fatalf("应拒绝 %q: %q", bad, msg)
		}
	}
	if _, err := runExport(env, `{"path":"out/report.txt","as":"zip"}`); err == nil {
		t.Fatal("非法 as 应拒绝")
	}
	if len(env.files) != n0 {
		t.Fatal("被拒绝的导出不应产生文件")
	}

	// ---- 超限：提示压缩 / 拆分，不读取内容 ----
	rt.mu.Lock()
	rt.files["/workspace/big.bin"] = strings.Repeat("x", maxFileSize+1)
	rt.mu.Unlock()
	if _, err := runExport(env, `{"path":"big.bin"}`); err == nil || !strings.Contains(err.Error(), "超过导出上限") || !strings.Contains(err.Error(), "压缩") || !strings.Contains(err.Error(), "拆分") {
		t.Fatalf("超限提示: %v", err)
	}
	if rt.hasCmd("cat -- '/workspace/big.bin'") {
		t.Fatal("超限文件不应被读取")
	}
	// 套餐单文件上限更低时以套餐为准
	ctx := context.Background()
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO plans (name, max_file_mb) VALUES ('小文件', 1)`)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='小文件'`, env.userID)
	rt.mu.Lock()
	rt.files["/workspace/mid.bin"] = strings.Repeat("y", 2<<20)
	rt.mu.Unlock()
	if _, err := runExport(env, `{"path":"mid.bin"}`); err == nil || !strings.Contains(err.Error(), "1.0 MB") {
		t.Fatalf("套餐上限: %v", err)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM subscriptions`)

	// ---- 旧版 agent 截断读取：按大小校验后分块读取，二进制完整 ----
	bin := make([]byte, 100<<10)
	_, _ = rand.Read(bin)
	rt.mu.Lock()
	rt.files["/workspace/out/img.png"] = string(bin)
	rt.catMax = 64 << 10
	rt.mu.Unlock()
	if _, err := runExport(env, `{"path":"out/img.png"}`); err != nil {
		t.Fatal(err)
	}
	img := env.files[len(env.files)-1]
	if _, b := e.call("GET", api5+"/files/"+img.ID, tok, nil); !bytes.Equal(b, bin) || img.Mime != "image/png" || img.Size != len(bin) {
		t.Fatalf("分块读取的二进制应完整: %d/%d %s", len(b), len(bin), img.Mime)
	}
	rt.mu.Lock()
	rt.catMax = 0
	rt.mu.Unlock()

	// ---- as=artifact：可预览类型同时作为产物 ----
	msg, err = runExport(env, `{"path":"out/page.html","as":"artifact"}`)
	if err != nil || !strings.Contains(msg, "产物") {
		t.Fatalf("artifact: %v %q", err, msg)
	}
	if inj := env.takeInjected(); !strings.Contains(inj, `<artifact identifier="export-page" type="html" title="page.html">`) || !strings.Contains(inj, "<h1>hi</h1>") {
		t.Fatalf("产物块: %q", inj)
	}
	if msg, _ := runExport(env, `{"path":"out/img.png","as":"artifact"}`); !strings.Contains(msg, "只作为附件") || env.takeInjected() != "" {
		t.Fatalf("二进制不应作为产物: %q", msg)
	}
}

func TestSandboxExportChatFlow(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{files: map[string]string{"/workspace/out/report.txt": "hello report", "/workspace/out/page.html": "<p>x</p>"}}
	e.codeSandbox(t, tok, rt)

	// ---- 沙箱对话：SSE file.created、消息 content.files 持久化、提示词 ----
	chat := newChat5(e, tok)
	s := e.streamChat(tok, chat, map[string]any{"text": "export it", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if !strings.Contains(s, "event: file.created") || !strings.Contains(s, `"name":"报告.txt"`) || !strings.Contains(s, `"kind":"file"`) {
		t.Fatalf("应推送 file.created:\n%s", s)
	}
	body := e.last()
	sp := systemOf(body)
	for _, w := range []string{"sandbox_export_file", "用户看不到沙箱", "不要只说", "退出码不是 0"} {
		if !strings.Contains(sp, w) {
			t.Fatalf("系统提示缺少 %q: %q", w, sp)
		}
	}
	descs := map[string]string{}
	for _, tl := range body["tools"].([]any) {
		fn := tl.(map[string]any)["function"].(map[string]any)
		descs[fn["name"].(string)] = fn["description"].(string)
	}
	for _, n := range []string{"sandbox_exec", "code_run", "sandbox_write_file"} {
		if !strings.Contains(descs[n], "sandbox_export_file") || !strings.Contains(descs[n], "用户看不到沙箱") {
			t.Fatalf("%s 描述应含导出指引: %q", n, descs[n])
		}
	}
	if descs["sandbox_export_file"] == "" {
		t.Fatal("沙箱对话应注册 sandbox_export_file")
	}
	var raw []byte
	if err := e.s.DB.QueryRow(context.Background(), `SELECT content FROM messages WHERE chat_id=$1 AND role='assistant' ORDER BY created_at DESC LIMIT 1`, chat).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var mc struct {
		Files []exportedFile
		Steps []step
	}
	_ = json.Unmarshal(raw, &mc)
	if len(mc.Files) != 1 || mc.Files[0].Name != "报告.txt" || mc.Files[0].ID == "" || mc.Files[0].Size != 12 || mc.Files[0].Kind != "file" {
		t.Fatalf("content.files 应持久化: %s", raw)
	}
	if len(mc.Steps) != 1 || strings.Contains(mc.Steps[0].Output, "/workspace") {
		t.Fatalf("工具结果不应含沙箱路径: %+v", mc.Steps)
	}
	// 刷新（重新取消息）后仍在
	if b := string(mustBody(e.call("GET", api5+"/chats/"+chat, tok, nil))); !strings.Contains(b, mc.Files[0].ID) {
		t.Fatalf("消息列表应带 files: %s", b)
	}
	if c, b := e.call("GET", api5+"/files/"+mc.Files[0].ID, tok, nil); c != 200 || string(b) != "hello report" {
		t.Fatalf("下载: %d %q", c, b)
	}

	// ---- as=artifact：正文里追加产物块并保存 ----
	chat2 := newChat5(e, tok)
	s = e.streamChat(tok, chat2, map[string]any{"text": "export page", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if !strings.Contains(s, "event: file.created") || !strings.Contains(s, `identifier=\"export-page\"`) {
		t.Fatalf("产物块应作为正文推送:\n%s", s)
	}
	var text string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT content->>'text' FROM messages WHERE chat_id=$1 AND role='assistant'`, chat2).Scan(&text)
	if len(parseArtifacts(text)) != 1 || parseArtifacts(text)[0].Content != "<p>x</p>" {
		t.Fatalf("保存的正文应含产物: %q", text)
	}

	// ---- Code 云端会话：auto / ask 注册，plan 不注册；提示词含导出指引 ----
	auto := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"})
	e.streamChat(tok, auto.ID, map[string]any{"text": "hello", "model": "demo"}, nil)
	if !contains(toolNames(e.last()), "sandbox_export_file") || !strings.Contains(systemOf(e.last()), "sandbox_export_file") {
		t.Fatalf("Code auto 应注册导出工具并有指引: %v", toolNames(e.last()))
	}
	ask := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "ask"})
	if st := codeToolSet(e.s.sandboxTools(), "ask")["sandbox_export_file"]; st.confirm {
		t.Fatal("导出工具在 ask 下不需要确认")
	}
	_ = ask
	plan := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "plan"})
	e.streamChat(tok, plan.ID, map[string]any{"text": "hello", "model": "demo"}, nil)
	if contains(toolNames(e.last()), "sandbox_export_file") || strings.Contains(systemOf(e.last()), "sandbox_export_file") {
		t.Fatalf("plan 不应注册导出工具: %v", toolNames(e.last()))
	}
	// 沙箱节点不可用时，普通对话不注册导出工具
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE sandbox_nodes SET enabled=false`)
	e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "hello", "model": "demo"}, nil)
	if contains(toolNames(e.last()), "sandbox_export_file") {
		t.Fatal("沙箱不可用时不应注册导出工具")
	}
}

func TestFmtExecFailureHint(t *testing.T) {
	out := fmtExec(sandbox.ExecResult{ExitCode: 1, Stderr: "zip error: Nothing to do!"})
	for _, w := range []string{"退出码：1", "标准错误", "zip error", "【命令失败】", "不要告诉用户已经完成", "sandbox_export_file"} {
		if !strings.Contains(out, w) {
			t.Fatalf("失败结果缺少 %q: %q", w, out)
		}
	}
	if out := fmtExec(sandbox.ExecResult{ExitCode: 127, Stderr: "sh: 1: zip: not found"}); !strings.Contains(out, "命令不存在") {
		t.Fatalf("127 应提示命令不存在: %q", out)
	}
	if out := fmtExec(sandbox.ExecResult{Stdout: "ok"}); strings.Contains(out, "命令失败") {
		t.Fatalf("成功不应提示失败: %q", out)
	}
}

func TestExportResolve(t *testing.T) {
	env := &toolEnv{workDir: "/workspace/sessions/abc"}
	for in, want := range map[string]string{"a.txt": "/workspace/sessions/abc/a.txt", "dist/": "/workspace/sessions/abc/dist", "/workspace/x.zip": "/workspace/x.zip",
		"../other/f": "/workspace/sessions/other/f", ".env.example": "/workspace/sessions/abc/.env.example"} {
		if got, err := exportResolve(env, in); err != nil || got != want {
			t.Fatalf("%q -> %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"../../../etc", "/tmp/x", "/workspacex/a", ".env", ".env.local", "k/server.pem", "a/.aws/credentials", ".npmrc"} {
		if _, err := exportResolve(env, bad); err == nil {
			t.Fatalf("应拒绝 %q", bad)
		}
	}
}
