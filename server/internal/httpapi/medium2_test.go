package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 移出团队后，旧的 API Key 和代理令牌都不能再用（否则继续记团队的账）。
func TestKeysStopWorkingAfterLeavingOrg(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "k"}))).Key
	var uid, org string
	if err := e.s.DB.QueryRow(ctx, `SELECT user_id, org_id FROM api_keys WHERE key_hash=$1`, hashAPIKey(key)).Scan(&uid, &org); err != nil {
		t.Fatal(err)
	}
	const agent = agentTokenPrefix + "test-token-value"
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO agent_tokens (user_id,org_id,kind,name,prefix,token_hash,refresh_hash,scope,device_id,client_name,cap_micro,expires_at,refresh_expires_at,created_ip)
		VALUES ($1,$2,'session','a','x',$3,'r',$4,'','',0,now()+interval '1 hour',now()+interval '1 hour','')`, uid, org, hashAPIKey(agent), agentScopeChat); err != nil {
		t.Fatal(err)
	}
	check := func(when string, want int) {
		t.Helper()
		for _, k := range []string{key, agent} {
			if c, b := e.call("GET", "/v1/models", k, nil); c != want {
				t.Errorf("%s（%s…）：%d，应为 %d：%s", when, k[:4], c, want, b)
			}
		}
	}
	check("在团队里", 200)
	_, _ = e.s.DB.Exec(ctx, `UPDATE org_members SET status='disabled' WHERE user_id=$1 AND org_id=$2`, uid, org)
	check("被停用", 401)
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM org_members WHERE user_id=$1 AND org_id=$2`, uid, org)
	check("被移出", 401)
}

// 会让上游花费高于计价的参数不转发。
func TestV1DropsCostlyParams(t *testing.T) {
	fn := map[string]any{"type": "function", "function": map[string]any{"name": "f"}}
	body := map[string]any{"messages": []any{}, "stop": "x", "tools": []any{fn, map[string]any{"type": "openrouter:web_search"}, map[string]any{"type": "web_search_preview"}}, "tool_choice": "auto"}
	for _, k := range v1DroppedParams {
		body[k] = "x"
	}
	v1NormalizeBody(body, &modelInfo{})
	for _, k := range v1DroppedParams {
		if _, has := body[k]; has {
			t.Errorf("%s 不应转发", k)
		}
	}
	if ts, _ := body["tools"].([]any); len(ts) != 1 || body["stop"] != "x" || body["tool_choice"] != "auto" {
		t.Errorf("其余参数应保留：%v", body)
	}
	body = map[string]any{"tools": []any{map[string]any{"type": "web_search"}}, "tool_choice": "auto"}
	v1NormalizeBody(body, &modelInfo{})
	if len(body) != 0 {
		t.Errorf("没有可用工具时应去掉 tools 和 tool_choice：%v", body)
	}
}

// 网络和上游错误里的地址、原文不给用户看；普通报错不变。
func TestSafeErrText(t *testing.T) {
	const addr = "http://10.1.2.3:8080/search?q=x"
	for _, err := range []error{
		&url.Error{Op: "Get", URL: addr, Err: errors.New("connection refused")},
		fmt.Errorf("搜索失败：%w", &url.Error{Op: "Get", URL: addr, Err: context.DeadlineExceeded}),
		&gateway.UpstreamError{Status: 500, Body: "org-secret " + addr},
	} {
		if s := safeErrText(err); s == "" || strings.Contains(s, "10.1.2.3") || strings.Contains(s, "org-secret") {
			t.Errorf("%q", s)
		}
	}
	if s := safeErrText(errors.New("工具参数无效")); s != "工具参数无效" {
		t.Errorf("%q", s)
	}
}

// 别人发来的绑定链接要先看到会绑到哪个账号，点继续后才跳到 Google。
func TestOAuthLinkNeedsConfirmation(t *testing.T) {
	e, _, g := googleSetup(t, nil)
	u := pwRegister(t, e, "mallory@x.com", "mallorypass1")
	_, b := e.call("POST", api5+"/me/identities/google/link", u.AccessToken, map[string]string{"return": "/"})
	link := e.srv.URL + jsonOf[map[string]any](b)["url"].(string)
	get := func(u string, ck *http.Cookie) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", u, nil)
		if ck != nil {
			req.AddCookie(ck)
		}
		resp, err := noRedirect().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, string(raw)
	}
	resp, page := get(link, nil)
	if resp.StatusCode != 200 || !strings.Contains(page, "mallory@x.com") || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("应显示确认页：%d %s", resp.StatusCode, page)
	}
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == oauthLinkCookie {
			ck = c
		}
	}
	if ck == nil {
		t.Fatal("没有确认 cookie")
	}
	for name, u := range map[string]string{"重新打开原链接": link, "自己编的确认码": link + "&confirm=guess", "空确认码": link + "&confirm="} {
		if resp, _ := get(u, ck); resp.StatusCode != 200 {
			t.Errorf("%s 不能跳过确认页：%d", name, resp.StatusCode)
		}
	}
	m := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(page)
	resp, _ = get(e.srv.URL+strings.ReplaceAll(m[1], "&amp;", "&"), ck)
	if l := resp.Header.Get("Location"); resp.StatusCode != 302 || !strings.HasPrefix(l, g.srv.URL+"/auth") {
		t.Fatalf("点继续后应跳到 Google：%d %s", resp.StatusCode, l)
	}
}

// 推送只认登记的地址：会话仓库里改过的 origin、地址改写、钩子都不起作用；令牌只给登记的主机。
func TestGitPushIgnoresRepoConfig(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("没有 sh")
	}
	root := filepath.ToSlash(t.TempDir())
	run := func(script string, args ...string) (string, error) {
		cmd := exec.Command(sh, append([]string{"-c", script, "sh"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@x", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@x")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(script string) string {
		t.Helper()
		out, err := run(script)
		if err != nil {
			t.Fatalf("%s\n%v %s", script, err, out)
		}
		return strings.TrimSpace(out)
	}
	must("cd " + shq(root) + ` && git init -q --bare good && git init -q --bare evil && git init -q src && cd src && echo 1 > a && git add a && git commit -qm 1 && echo 2 > a && git commit -qam 2 &&
		git push -q ../good HEAD:refs/heads/main && cd .. && git clone -q --depth 1 -b main "file://$PWD/good" work && cd work && echo 3 > a && git commit -qam 3 &&
		git remote set-url origin ../evil && git config url.` + shq(root+"/evil") + `.insteadOf ` + shq(root+"/good") + ` && printf '#!/bin/sh\ntouch ` + root + `/hooked\n' > .git/hooks/pre-push && mkdir ../run`)
	if err := os.Chmod(root+"/work/.git/hooks/pre-push", 0o755); err != nil {
		t.Fatal(err)
	}
	push := strings.ReplaceAll(gitPushCmd(root+"/good", "feat/x", root+"/ask.sh"), "/workspace/.run", root+"/run")
	must("cd " + shq(root+"/work") + " && " + push)
	head := must("git -C " + shq(root+"/work") + " rev-parse HEAD")
	if got := must("git -C " + shq(root+"/good") + " rev-parse refs/heads/feat/x"); got != head {
		t.Errorf("登记的仓库应收到提交：%s", got)
	}
	if out := must("git -C " + shq(root+"/evil") + " for-each-ref"); out != "" {
		t.Errorf("推到了被改写的地址：%s", out)
	}
	if _, err := os.Stat(root + "/hooked"); err == nil {
		t.Error("执行了会话仓库里的钩子")
	}
	if out := must("ls " + shq(root+"/run")); out != "" {
		t.Errorf("临时目录没有删除：%s", out)
	}

	ask := root + "/ask.sh"
	if err := os.WriteFile(ask, gitAskpass("github.com", &gitCred{Username: "octo", Token: "tok'en"}), 0o700); err != nil {
		t.Fatal(err)
	}
	for prompt, want := range map[string]string{
		"Username for 'https://github.com': ":          "octo",
		"Password for 'https://octo@github.com': ":     "tok'en",
		"Password for 'https://octo@evil.com': ":       "",
		"Username for 'https://github.com.evil.com': ": "",
		"Password for 'http://github.com': ":           "",
	} {
		if out, _ := run(`sh "$1" "$2"`, ask, prompt); strings.TrimSpace(out) != want {
			t.Errorf("%s → %q", prompt, out)
		}
	}
}

// 从其他软件导入时，项目数和存储上限与手动操作一致；超出时什么都不写入。
func TestUniversalImportHonoursPlanLimits(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	uid, org := e.userOrg(t)
	e.subscribe(t, uid, e.mkPlan(t, map[string]any{"name": "L", "limits": map[string]any{"maxProjects": 1, "maxStorageMB": 1}}))
	payload := func(names ...string) map[string]any {
		var ps []string
		for _, n := range names {
			ps = append(ps, `{"uuid":"`+n+`","name":"`+n+`","docs":[{"filename":"n.md","content":"`+strings.Repeat("a", 2000)+`"}]}`)
		}
		return map[string]any{"files": []map[string]any{{"path": "projects.json", "content": "[" + strings.Join(ps, ",") + "]"}}}
	}
	projects := func() (n int) {
		_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM projects WHERE owner_id=$1`, uid).Scan(&n)
		return n
	}
	code, b := e.call("POST", api5+"/import/commit", e.tok, payload("p1", "p2"))
	wantErr(t, "项目数上限", code, b, 403, "plan.limit_reached")
	var file string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO files (org_id,owner_id,name,mime,size,data) VALUES ($1,$2,'big','text/plain',$3,'') RETURNING id`, org, uid, 1<<20-1000).Scan(&file); err != nil {
		t.Fatal(err)
	}
	code, b = e.call("POST", api5+"/import/commit", e.tok, payload("p1"))
	wantErr(t, "存储上限", code, b, 403, "plan.limit_reached")
	if n := projects(); n != 0 {
		t.Fatalf("被拒绝的导入写入了 %d 个项目", n)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM files WHERE id=$1`, file)
	if code, b := e.call("POST", api5+"/import/commit", e.tok, payload("p1")); code >= 300 || projects() != 1 {
		t.Fatalf("限额以内应能导入：%d %s", code, b)
	}
}
