package httpapi

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"sort"
	"strings"
	"testing"
)

type zf struct {
	name string
	body string
	mode os.FileMode // 0 = 普通文件
}

func zipOf(t *testing.T, fs ...zf) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range fs {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if f.mode != 0 {
			h.SetMode(f.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f.body))
	}
	zw.Close()
	return buf.Bytes()
}

// readTarGz 读出规范化后的 tar.gz：路径 → 内容（目录内容为 "<dir>"）。
func readTarGz(t *testing.T, b []byte) map[string]string {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeDir {
			out[strings.TrimSuffix(h.Name, "/")] = "<dir>"
			continue
		}
		if h.Typeflag != tar.TypeReg {
			t.Fatalf("规范化结果不应含非普通文件: %v", h.Typeflag)
		}
		c, _ := io.ReadAll(tr)
		out[h.Name] = string(c)
	}
}

func withLimits(l archiveLimitsT) func() {
	old := archiveLimits
	archiveLimits = l
	return func() { archiveLimits = old }
}

func TestArchiveSanitize(t *testing.T) {
	ok := func(data []byte) (map[string]string, archiveStats) {
		var out bytes.Buffer
		st, err := buildSanitizedTar(data, &out)
		if err != nil {
			t.Fatalf("应成功: %v", err)
		}
		return readTarGz(t, out.Bytes()), st
	}
	bad := func(name string, data []byte, code string) {
		t.Helper()
		var out bytes.Buffer
		_, err := buildSanitizedTar(data, &out)
		if err == nil || err.code != code {
			t.Fatalf("%s: 期望 %s，实际 %v", name, code, err)
		}
		if strings.Contains(err.msg, "/tmp") || strings.Contains(err.msg, "lunaris-archive") {
			t.Fatalf("%s: 错误信息泄露路径: %s", name, err.msg)
		}
	}

	// 正常 + 忽略 __MACOSX / .DS_Store + 空目录
	got, st := ok(zipOf(t, zf{"a.txt", "A", 0}, zf{"src/main.go", "pkg", 0}, zf{"run.sh", "#!/bin/sh", 0o755},
		zf{"__MACOSX/._a.txt", "x", 0}, zf{".DS_Store", "x", 0}, zf{"src/.DS_Store", "x", 0}, zf{"empty/", "", os.ModeDir | 0o755}))
	if len(got) != 4 || got["a.txt"] != "A" || got["src/main.go"] != "pkg" || got["empty"] != "<dir>" || st.Files != 3 || st.Stripped {
		t.Fatalf("正常解压: %v %+v", got, st)
	}

	// 单一顶层目录去壳
	got, st = ok(zipOf(t, zf{"proj/", "", os.ModeDir | 0o755}, zf{"proj/a.txt", "A", 0}, zf{"proj/src/b.go", "B", 0}, zf{"__MACOSX/proj/._a", "x", 0}))
	if _, has := got["proj/a.txt"]; has || got["a.txt"] != "A" || got["src/b.go"] != "B" || !st.Stripped {
		t.Fatalf("去壳: %v %+v", got, st)
	}
	// 顶层同时有文件：不去壳
	got, _ = ok(zipOf(t, zf{"proj/a.txt", "A", 0}, zf{"README", "r", 0}))
	if got["proj/a.txt"] != "A" || got["README"] != "r" {
		t.Fatalf("不应去壳: %v", got)
	}

	// 路径穿越与各类非法名
	for _, n := range []string{"../evil", "a/../../evil", "a/../b", "/etc/passwd", "C:/x", "c:evil", `..\evil`, `a\b`, `\abs`, "a\x00b", "a\nb", "x/./../y"} {
		bad("名字 "+n, zipOf(t, zf{n, "x", 0}), "code.archive_invalid")
	}
	bad("段过长", zipOf(t, zf{strings.Repeat("a", 256), "x", 0}), "code.archive_invalid")
	bad("路径过长", zipOf(t, zf{strings.Repeat("abcdefgh/", 120) + "f", "x", 0}), "code.archive_invalid")
	bad("非 UTF-8", zipOf(t, zf{"\xff\xfe.txt", "x", 0}), "code.archive_invalid")
	// 符号链接 / 设备文件
	bad("符号链接", zipOf(t, zf{"ok.txt", "x", 0}, zf{"link", "/etc/passwd", os.ModeSymlink | 0o777}), "code.archive_invalid")
	bad("设备文件", zipOf(t, zf{"dev", "", os.ModeDevice | os.ModeCharDevice | 0o666}), "code.archive_invalid")
	bad("命名管道", zipOf(t, zf{"p", "", os.ModeNamedPipe | 0o666}), "code.archive_invalid")
	// 重复 / 文件目录冲突
	bad("重复", zipOf(t, zf{"a", "1", 0}, zf{"a", "2", 0}), "code.archive_invalid")
	bad("文件当目录", zipOf(t, zf{"a", "1", 0}, zf{"a/b", "2", 0}), "code.archive_invalid")
	// 魔数
	bad("非压缩包", []byte("hello world, not a zip"), "code.archive_invalid")
	bad("空压缩包", zipOf(t), "code.archive_invalid")
	bad("只有被忽略的内容", zipOf(t, zf{"__MACOSX/a", "x", 0}), "code.archive_invalid")
	bad("损坏", append([]byte("PK\x03\x04"), bytes.Repeat([]byte{1}, 50)...), "code.archive_invalid")

	// 限制
	defer withLimits(archiveLimitsT{Entries: 5, File: 1 << 10, Total: 3 << 10})()
	bad("条目数", zipOf(t, zf{"1", "", 0}, zf{"2", "", 0}, zf{"3", "", 0}, zf{"4", "", 0}, zf{"5", "", 0}, zf{"6", "", 0}), "code.archive_too_large")
	bad("单文件", zipOf(t, zf{"big", strings.Repeat("x", 1025), 0}), "code.archive_too_large")
	bad("总大小", zipOf(t, zf{"a", strings.Repeat("x", 1000), 0}, zf{"b", strings.Repeat("y", 1000), 0}, zf{"c", strings.Repeat("z", 1000), 0}, zf{"d", strings.Repeat("w", 1000), 0}), "code.archive_too_large")
	ok(zipOf(t, zf{"a", strings.Repeat("x", 1024), 0}))
}

func TestArchiveZipLyingHeader(t *testing.T) {
	// 头部声明比实际小：必须拒绝，且不能写出超过声明的内容
	data := zipOf(t, zf{"a.txt", strings.Repeat("x", 100), 0})
	patched := bytes.ReplaceAll(data, []byte{100, 0, 0, 0}, []byte{10, 0, 0, 0})
	var out bytes.Buffer
	if _, err := buildSanitizedTar(patched, &out); err == nil {
		t.Fatal("声明与实际不符应被拒绝")
	}
}

func TestArchiveBombRatio(t *testing.T) {
	data := zipOf(t, zf{"zeros", strings.Repeat("\x00", 12<<20), 0})
	if len(data) > 200<<10 {
		t.Fatalf("测试数据压缩得不够小: %d", len(data))
	}
	var out bytes.Buffer
	_, err := buildSanitizedTar(data, &out)
	if err == nil || err.code != "code.archive_invalid" || !strings.Contains(err.msg, "压缩比") {
		t.Fatalf("应按压缩比拒绝: %v", err)
	}
}

func targzOf(t *testing.T, hs []tar.Header, bodies []string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i, h := range hs {
		h := h
		h.Size = int64(len(bodies[i]))
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = tw.Write([]byte(bodies[i]))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestArchiveTarGz(t *testing.T) {
	good := targzOf(t, []tar.Header{
		{Name: "repo/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "repo/a.txt", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "repo/bin/run", Typeflag: tar.TypeReg, Mode: 0o755},
	}, []string{"", "A", "R"})
	var out bytes.Buffer
	st, err := buildSanitizedTar(good, &out)
	if err != nil {
		t.Fatal(err)
	}
	got := readTarGz(t, out.Bytes())
	if got["a.txt"] != "A" || got["bin/run"] != "R" || !st.Stripped || st.Files != 2 {
		t.Fatalf("tar.gz: %v %+v", got, st)
	}
	for _, h := range []tar.Header{
		{Name: "../x", Typeflag: tar.TypeReg},
		{Name: "/abs", Typeflag: tar.TypeReg},
		{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "h", Typeflag: tar.TypeLink, Linkname: "a"},
		{Name: "c", Typeflag: tar.TypeChar},
	} {
		var o bytes.Buffer
		if _, err := buildSanitizedTar(targzOf(t, []tar.Header{h}, []string{"x"}), &o); err == nil || err.code != "code.archive_invalid" {
			t.Fatalf("tar 条目 %+v 应被拒绝: %v", h, err)
		}
	}
	defer withLimits(archiveLimitsT{Entries: 20, File: 1 << 10, Total: 2 << 10})()
	var o bytes.Buffer
	_, aerr := buildSanitizedTar(targzOf(t, []tar.Header{{Name: "f", Typeflag: tar.TypeReg}}, []string{strings.Repeat("x", 2000)}), &o)
	if aerr == nil || aerr.code != "code.archive_too_large" {
		t.Fatalf("tar 单文件超限: %v", aerr)
	}
	var hs []tar.Header
	var bs []string
	for _, n := range []string{"a", "b", "c"} {
		hs = append(hs, tar.Header{Name: n, Typeflag: tar.TypeReg})
		bs = append(bs, strings.Repeat("x", 900))
	}
	if _, aerr := buildSanitizedTar(targzOf(t, hs, bs), &o); aerr == nil || aerr.code != "code.archive_too_large" {
		t.Fatalf("tar 总量超限: %v", aerr)
	}
}

// ---------- 接口层 ----------

func (f *fakeRT) uploadedArchive() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.files {
		if strings.Contains(k, "/.run/archive-") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b []byte
	for _, k := range keys {
		b = append(b, f.files[k]...)
	}
	return b
}

func TestCodeArchiveCreate(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{}
	upload := func(token, name string, data []byte) string {
		c, b := e.upload(api5+"/files", token, name, "application/octet-stream", data)
		if c != 201 {
			t.Fatalf("上传: %d %s", c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	create := func(token string, code map[string]any) (int, []byte) {
		return e.call("POST", api5+"/chats", token, map[string]any{"mode": "code", "code": code})
	}
	zipID := upload(tok, "proj.zip", zipOf(t, zf{"proj/main.go", "package main", 0}, zf{"proj/docs/a.md", "# a", 0}))
	txtID := upload(tok, "fake.zip", []byte("this is not a zip, just text"))

	// 参数校验先于一切
	for _, code := range []map[string]any{
		{"environment": "cloud", "archiveFileId": zipID, "repo": "https://github.com/a/b.git"},
		{"environment": "cloud", "archiveFileId": zipID, "branch": "main"},
		{"environment": "local", "archiveFileId": zipID},
		{"environment": "cloud", "archiveFileId": "not-a-uuid"},
	} {
		if c, b := create(tok, code); c != 400 || errCode(b) != "request.invalid" {
			t.Fatalf("应 400 request.invalid: %v -> %d %s", code, c, b)
		}
	}
	// 他人的文件 ID
	c, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	if c != 201 {
		t.Fatalf("register: %d %s", c, b)
	}
	other := jsonOf[tokenPair](b).AccessToken
	if c, b := create(other, map[string]any{"environment": "cloud", "archiveFileId": zipID}); c != 404 || errCode(b) != "file.not_found" {
		t.Fatalf("他人文件应被拒: %d %s", c, b)
	}
	if c, b := create(tok, map[string]any{"environment": "cloud", "archiveFileId": "00000000-0000-0000-0000-000000000000"}); c != 404 {
		t.Fatalf("不存在的文件: %d %s", c, b)
	}
	// 不是 zip（魔数不对，哪怕扩展名是 .zip）
	if c, b := create(tok, map[string]any{"environment": "cloud", "archiveFileId": txtID}); c != 400 || errCode(b) != "code.archive_invalid" {
		t.Fatalf("非 zip: %d %s", c, b)
	}
	// 沙箱不可用：与 Git 入口一致 503，且不留对话
	if c, b := create(tok, map[string]any{"environment": "cloud", "archiveFileId": zipID}); c != 503 || errCode(b) != "code.sandbox_unavailable" {
		t.Fatalf("无沙箱应 503: %d %s", c, b)
	}
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n)
	if n != 0 {
		t.Fatalf("失败不应留下对话: %d", n)
	}

	e.codeSandbox(t, tok, rt)

	// 成功：工作目录里是去壳后的内容
	c, b = create(tok, map[string]any{"environment": "cloud", "archiveFileId": zipID, "permission": "auto"})
	if c != 201 {
		t.Fatalf("创建: %d %s", c, b)
	}
	cs := jsonOf[chatInfo](b)
	wantDir := "/workspace/sessions/" + cs.ID[:8]
	if cs.Code == nil || cs.Code.Dir != wantDir || cs.Code.Archive != "proj.zip" || cs.Code.Repo != "" || cs.Code.Permission != "auto" {
		t.Fatalf("会话: %+v", cs.Code)
	}
	if !rt.hasCmd("tar -xzf - -C '"+wantDir+"'") || rt.hasCmd("git clone") {
		t.Fatalf("命令: %q", rt.commands())
	}
	got := readTarGz(t, rt.uploadedArchive())
	if got["main.go"] != "package main" || got["docs/a.md"] != "# a" {
		t.Fatalf("上传到沙箱的内容: %v", got)
	}

	// 超限：413，不留对话，不碰沙箱
	before := len(rt.commands())
	restore := withLimits(archiveLimitsT{Entries: 100, File: 10, Total: 100})
	bigID := upload(tok, "big.zip", zipOf(t, zf{"a.txt", strings.Repeat("x", 50), 0}))
	if c, b := create(tok, map[string]any{"environment": "cloud", "archiveFileId": bigID}); c != 413 || errCode(b) != "code.archive_too_large" {
		t.Fatalf("超限: %d %s", c, b)
	}
	restore()
	if len(rt.commands()) != before {
		t.Fatal("校验失败不应访问沙箱")
	}
	// 沙箱里 tar 失败：回滚，且不泄露沙箱 stderr
	var n2 int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n2)
	rt.mu.Lock()
	rt.tarErr = "tar: short read"
	rt.mu.Unlock()
	if c, b := create(tok, map[string]any{"environment": "cloud", "archiveFileId": zipID}); c != 400 || errCode(b) != "code.archive_invalid" || strings.Contains(string(b), "short read") {
		t.Fatalf("沙箱解压失败: %d %s", c, b)
	}
	var n3 int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n3)
	if n3 != n2 || !rt.hasCmd("rm -rf '/workspace/.run/archive-") {
		t.Fatalf("失败应回滚: %d -> %d", n2, n3)
	}
	// 项目配置不接受 archiveFileId
	if c, b := e.call("POST", api5+"/projects", tok, map[string]any{"name": "p", "code": map[string]any{"environment": "cloud", "archiveFileId": zipID}}); c != 400 {
		t.Fatalf("项目配置应拒绝: %d %s", c, b)
	}
}
