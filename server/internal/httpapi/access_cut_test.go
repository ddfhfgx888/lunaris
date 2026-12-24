package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// 每个用例：管理员 adm + 普通用户 u，返回两人的令牌与 u 的 id。
func cutSetup(t *testing.T) (e *env, adm string, u tokenPair, uid string) {
	e, _, adm = m5Setup(t)
	c, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
	if c != 201 {
		t.Fatalf("注册: %d %s", c, b)
	}
	u = jsonOf[tokenPair](b)
	cl, err := e.s.Signer.Parse(u.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	return e, adm, u, cl.UserID
}

func (e *env) patchUser(t *testing.T, adm, uid string, body map[string]any) {
	t.Helper()
	if c, b := e.call("PATCH", api5+"/platform/users/"+uid, adm, body); c != 204 {
		t.Fatalf("改用户: %d %s", c, b)
	}
}

// 撤销平台管理员后，旧令牌立刻没有管理权限，也不能靠切换团队续出新的管理员令牌。
func TestDemotedAdminLosesAccessImmediately(t *testing.T) {
	e, adm, u, uid := cutSetup(t)
	e.patchUser(t, adm, uid, map[string]any{"platformRole": "admin"})
	if c, _ := e.call("GET", api5+"/platform/users", u.AccessToken, nil); c != 200 {
		t.Fatalf("提升后应可访问: %d", c)
	}
	e.patchUser(t, adm, uid, map[string]any{"platformRole": ""})
	if c, _ := e.call("GET", api5+"/platform/users", u.AccessToken, nil); c != 403 {
		t.Errorf("降级后旧令牌访问后台: %d，应为 403", c)
	}
	cl, _ := e.s.Signer.Parse(u.AccessToken)
	c, b := e.call("POST", api5+"/auth/switch-org", u.AccessToken, map[string]string{"refreshToken": u.RefreshToken, "orgId": cl.OrgID})
	if c != 200 {
		t.Fatalf("切换团队: %d %s", c, b)
	}
	tp := jsonOf[tokenPair](b)
	if ncl, err := e.s.Signer.Parse(tp.AccessToken); err != nil || ncl.PlatformRole != "" {
		t.Errorf("续出的令牌角色 %q（%v）", ncl.PlatformRole, err)
	}
	if c, _ := e.call("GET", api5+"/platform/users", tp.AccessToken, nil); c != 403 {
		t.Errorf("续签后访问后台: %d，应为 403", c)
	}
}

func TestDisabledAndLoggedOutTokensRejected(t *testing.T) {
	for _, how := range []string{"disable", "logout"} {
		t.Run(how, func(t *testing.T) {
			e, adm, u, uid := cutSetup(t)
			key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", u.AccessToken, map[string]any{"name": "cli"}))).Key
			ctx := context.Background()
			ws, _, err := websocket.Dial(ctx, strings.Replace(e.srv.URL, "http", "ws", 1)+api5+"/ws?deviceId=d1", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + u.AccessToken}}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			if how == "disable" {
				e.patchUser(t, adm, uid, map[string]any{"status": "disabled"})
			} else if c, b := e.call("POST", api5+"/platform/users/"+uid+"/logout", adm, nil); c != 200 {
				t.Fatalf("强制下线: %d %s", c, b)
			}
			for _, x := range [][2]string{{"GET", "/me"}, {"POST", "/chats"}, {"POST", "/api-keys"}} {
				if c, _ := e.call(x[0], api5+x[1], u.AccessToken, map[string]any{"name": "x"}); c != 401 {
					t.Errorf("%s %s: %d，应为 401", x[0], x[1], c)
				}
			}
			if c, _ := e.call("POST", api5+"/auth/refresh", "", map[string]string{"refreshToken": u.RefreshToken}); c != 401 {
				t.Errorf("刷新: %d，应为 401", c)
			}
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			for err = nil; err == nil; {
				_, _, err = ws.Read(rctx)
			}
			if rctx.Err() != nil {
				t.Error("WebSocket 没有被断开")
			}
			wantKey := map[string]int{"disable": 401, "logout": 200}[how] // 强制下线只针对登录，用户自己的 Key 继续有效
			if c, _ := e.call("GET", "/v1/models", key, nil); c != wantKey {
				t.Errorf("API Key: %d，应为 %d", c, wantKey)
			}
			if how == "disable" { // 重新启用后旧令牌不会复活
				e.patchUser(t, adm, uid, map[string]any{"status": "active"})
				if c, _ := e.call("GET", api5+"/me", u.AccessToken, nil); c != 401 {
					t.Errorf("重新启用后旧令牌: %d，应为 401", c)
				}
			}
		})
	}
}

// 正在输出的回复（站内与 /v1）在停用账号后马上中断。
func TestDisableStopsRunningStreams(t *testing.T) {
	for _, kind := range []string{"chat", "v1"} {
		t.Run(kind, func(t *testing.T) {
			e, adm, u, uid := cutSetup(t)
			gone := make(chan struct{}, 4)
			e.mu.Lock()
			e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
				if s, _ := body["stream"].(bool); !s {
					return false
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for range 1500 { // 约 30 秒
					if r.Context().Err() != nil {
						gone <- struct{}{}
						return true
					}
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"word \"}}]}\n\n")
					w.(http.Flusher).Flush()
					time.Sleep(20 * time.Millisecond)
				}
				return true
			}
			e.mu.Unlock()
			path, tok := "", u.AccessToken
			var body map[string]any
			if kind == "chat" {
				path, body = api5+"/chats/"+newChat5(e, tok)+"/messages", map[string]any{"text": "hi", "model": "demo", "search": "off"}
			} else {
				tok = jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "cli"}))).Key
				path, body = "/v1/chat/completions", map[string]any{"model": "demo", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
			}
			bb, _ := json.Marshal(body)
			req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(bb))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("状态 %d", resp.StatusCode)
			}
			buf, got := make([]byte, 4096), ""
			for !strings.Contains(got, "word") {
				n, err := resp.Body.Read(buf)
				got += string(buf[:n])
				if err != nil {
					t.Fatalf("没有收到输出: %v %s", err, got)
				}
			}
			e.patchUser(t, adm, uid, map[string]any{"status": "disabled"})
			select {
			case <-gone:
			case <-time.After(5 * time.Second):
				t.Error("停用后上游调用仍在继续")
			}
		})
	}
}

// 管理员重置密码：旧的 API Key 一并失效；本人改密码不动 Key。
func TestPasswordResetRevokesKeys(t *testing.T) {
	e, adm, u, uid := cutSetup(t)
	mk := func(tok string) string {
		return jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "cli"}))).Key
	}
	key := mk(u.AccessToken)
	c, b := e.call("POST", api5+"/me/password", u.AccessToken, map[string]string{"oldPassword": "password1", "newPassword": "password2"})
	if c != 200 {
		t.Fatalf("改密码: %d %s", c, b)
	}
	if c, _ := e.call("GET", "/v1/models", key, nil); c != 200 {
		t.Errorf("本人改密码后 Key: %d，应为 200", c)
	}
	if c, b := e.call("POST", api5+"/platform/users/"+uid+"/reset-password", adm, nil); c != 200 {
		t.Fatalf("重置密码: %d %s", c, b)
	}
	if c, _ := e.call("GET", "/v1/models", key, nil); c != 401 {
		t.Errorf("管理员重置密码后 Key: %d，应为 401", c)
	}
}
