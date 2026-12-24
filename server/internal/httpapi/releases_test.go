package httpapi

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCmpVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.2.10", "1.2.9", 1}, {"1.0", "1.0.0", 0}, {"2.0.0", "10.0.0", -1},
		{"1.0.0-beta.1", "1.0.0", -1}, {"v1.1.0", "1.0.9", 1},
	} {
		if got := cmpVersion(c.a, c.b); got != c.want {
			t.Errorf("cmpVersion(%q,%q)=%d 想要 %d", c.a, c.b, got, c.want)
		}
	}
}

func TestReleases(t *testing.T) {
	t.Setenv("LUNARIS_RELEASE_DIR", t.TempDir())
	e, _, tok := m5Setup(t)
	plain := extUser(t, e, tok, "u@x.com")

	// 只有平台管理员能管理版本
	if c, _ := e.call("GET", api5+"/platform/releases", plain, nil); c != 403 {
		t.Fatalf("普通用户应 403，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/releases", tok, map[string]any{"platform": "mac", "version": "1.0.0"}); c != 400 {
		t.Fatalf("非法平台应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/releases", tok, map[string]any{"platform": "windows", "version": "abc"}); c != 400 {
		t.Fatalf("非法版本号应 400，得到 %d", c)
	}
	mk := func(plat, ver string, extra map[string]any) string {
		body := map[string]any{"platform": plat, "version": ver, "notes": "修复若干问题"}
		for k, v := range extra {
			body[k] = v
		}
		c, b := e.call("POST", api5+"/platform/releases", tok, body)
		if c != 201 {
			t.Fatalf("建版本 %s: %d %s", ver, c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	id1 := mk("windows", "1.0.0", nil)
	if c, _ := e.call("POST", api5+"/platform/releases", tok, map[string]any{"platform": "windows", "version": "1.0.0"}); c != 409 {
		t.Fatalf("重复版本应 409，得到 %d", c)
	}
	// 没有安装包也没有下载地址，不能发布
	if c, _ := e.call("PATCH", api5+"/platform/releases/"+id1, tok, map[string]any{"published": true}); c != 400 {
		t.Fatalf("无安装包不能发布，得到 %d", c)
	}
	// 上传安装包：服务端算出 sha256 / sha512
	data := bytes.Repeat([]byte("installer"), 1000)
	rq := httptest.NewRequest("PUT", api5+"/platform/releases/"+id1+"/file", bytes.NewReader(data))
	rq.Header.Set("X-File-Name", "Lunaris Setup 1.0.0.exe")
	c, b := e.raw("PUT", api5+"/platform/releases/"+id1+"/file?name=Lunaris%20Setup%201.0.0.exe", tok, bytes.NewReader(data), "application/octet-stream")
	if c != 200 {
		t.Fatalf("上传: %d %s", c, b)
	}
	sum := sha512.Sum512(data)
	if got := jsonOf[struct{ Sha512 string }](b).Sha512; got != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("sha512 不对: %s", got)
	}
	if c, _ := e.raw("PUT", api5+"/platform/releases/"+id1+"/file?name=../evil.exe", tok, bytes.NewReader(data), "application/octet-stream"); c != 400 {
		t.Fatalf("危险文件名应 400，得到 %d", c)
	}
	// 未发布前公开接口看不到
	c, b = e.call("GET", api5+"/updates/windows/latest?current=0.9.0", "", nil)
	if c != 200 || strings.Contains(string(b), `"updateAvailable":true`) {
		t.Fatalf("未发布不应有更新: %d %s", c, b)
	}
	if c, _ := e.call("PATCH", api5+"/platform/releases/"+id1, tok, map[string]any{"published": true}); c != 204 {
		t.Fatalf("发布: %d", c)
	}
	id2 := mk("windows", "1.1.0", map[string]any{"downloadUrl": "https://example.com/Lunaris-1.1.0.exe", "minSupported": "1.0.5", "published": true})

	// 最新版本与强制更新判断
	chk := func(plat, cur string) map[string]any {
		_, b := e.call("GET", api5+"/updates/"+plat+"/latest?current="+cur, "", nil)
		return jsonOf[map[string]any](b)
	}
	if m := chk("windows", "1.0.0"); m["version"] != "1.1.0" || m["updateAvailable"] != true || m["force"] != true {
		t.Fatalf("低于最低支持版本应强制更新: %v", m)
	}
	if m := chk("windows", "1.0.7"); m["updateAvailable"] != true || m["force"] != false {
		t.Fatalf("高于最低支持版本不强制: %v", m)
	}
	if m := chk("windows", "1.1.0"); m["updateAvailable"] != false {
		t.Fatalf("已是最新: %v", m)
	}
	if m := chk("android", "1.0.0"); m["updateAvailable"] != false {
		t.Fatalf("android 没有版本: %v", m)
	}

	// 回退到只有上传文件的 1.0.0：下线 1.1.0 后 latest.yml 指向它
	_, _ = e.call("PATCH", api5+"/platform/releases/"+id2, tok, map[string]any{"published": false})
	c, b = e.call("GET", api5+"/updates/windows/latest.yml", "", nil)
	if c != 200 || !strings.Contains(string(b), "version: 1.0.0") || !strings.Contains(string(b), "files/Lunaris Setup 1.0.0.exe") || !strings.Contains(string(b), "sha512: "+base64.StdEncoding.EncodeToString(sum[:])) {
		t.Fatalf("latest.yml 不对: %d %s", c, b)
	}
	// 下载与 Range（同时兼容 /files/{name} 与旧版直连 /{name}）
	c, b = e.call("GET", api5+"/updates/windows/files/Lunaris%20Setup%201.0.0.exe", "", nil)
	if c != 200 || len(b) != len(data) {
		t.Fatalf("下载: %d %d", c, len(b))
	}
	c, b = e.call("GET", api5+"/updates/windows/Lunaris%20Setup%201.0.0.exe", "", nil)
	if c != 200 || len(b) != len(data) {
		t.Fatalf("兼容旧版直连下载: %d %d", c, len(b))
	}
	if c, _ := e.call("GET", api5+"/updates/windows/files/nope.exe", "", nil); c != 404 {
		t.Fatalf("不存在应 404，得到 %d", c)
	}
	// 删除
	if c, _ := e.call("DELETE", api5+"/platform/releases/"+id1, tok, nil); c != 204 {
		t.Fatalf("删除: %d", c)
	}
	if c, _ := e.call("GET", api5+"/updates/windows/files/Lunaris%20Setup%201.0.0.exe", "", nil); c != 404 {
		t.Fatalf("删除后应 404，得到 %d", c)
	}
}
