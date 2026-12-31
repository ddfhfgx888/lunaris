package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/db"
)

// 需要 LUNARIS_TEST_DATABASE_URL（开发库：postgres://lunaris:lunaris@127.0.0.1:5433/lunaris）。
func TestEndToEndChat(t *testing.T) {
	url := os.Getenv("LUNARIS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("未设置 LUNARIS_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx, `TRUNCATE server_instances, operator_actions, operator_runs, invitations, audit_logs, usage_records, redemptions, redeem_codes, redeem_batches, credit_ledger, credit_accounts, subscriptions, plans, messages, chats, models, channels, settings, user_sessions, org_members, users CASCADE`)
	_, _ = pool.Exec(ctx, `DELETE FROM organizations`) // 不能 TRUNCATE：会级联清空内置角色

	// 假的 OpenAI 兼容上游
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			http.Error(w, "bad key", 401)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range []string{`{"choices":[{"delta":{"reasoning_content":"想"}}]}`, `{"choices":[{"delta":{"content":"你"}}]}`, `{"choices":[{"delta":{"content":"好"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`} {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	vault, _ := auth.NewVault(strings.Repeat("ab", 32))
	srv := httptest.NewServer(NewRouter(Deps{Version: "t", DB: pool, Signer: auth.NewSigner([]byte(strings.Repeat("s", 32))), Vault: vault}))
	defer srv.Close()

	call := func(method, path, token string, body any) (int, []byte) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+"/api/v1"+path, rd)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// 首个账号成为管理员；第二个账号在关闭注册后被拒绝
	code, b := call("POST", "/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register: %d %s", code, b)
	}
	var tp tokenPair
	_ = json.Unmarshal(b, &tp)
	// 默认是开放注册；管理员关闭后第二个账号被拒绝
	if code, b = call("PUT", "/platform/settings/registration", tp.AccessToken, "closed"); code != 204 {
		t.Fatalf("关闭注册: %d %s", code, b)
	}
	if code, _ = call("POST", "/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"}); code != 403 {
		t.Fatalf("第二个账号应被拒绝，得到 %d", code)
	}
	if code, _ = call("POST", "/auth/login", "", map[string]string{"email": "a@x.com", "password": "wrong-pass"}); code != 401 {
		t.Fatalf("错误密码应 401，得到 %d", code)
	}

	// 未配置模型时发送失败
	_, b = call("POST", "/chats", tp.AccessToken, map[string]any{})
	var chat struct{ ID string }
	_ = json.Unmarshal(b, &chat)
	if code, _ = call("POST", "/chats/"+chat.ID+"/messages", tp.AccessToken, map[string]string{"text": "hi", "model": "m"}); code != 400 {
		t.Fatalf("未配置模型应 400，得到 %d", code)
	}

	// 管理员配置渠道与模型
	code, b = call("POST", "/platform/channels", tp.AccessToken, map[string]any{"name": "t", "baseUrl": upstream.URL, "keys": []string{"sk-test"}})
	if code != 201 {
		t.Fatalf("channel: %d %s", code, b)
	}
	var ch struct{ ID string }
	_ = json.Unmarshal(b, &ch)
	if code, b = call("POST", "/platform/models", tp.AccessToken, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"}); code != 201 {
		t.Fatalf("model: %d %s", code, b)
	}
	_, b = call("GET", "/platform/channels", tp.AccessToken, nil)
	if bytes.Contains(b, []byte("sk-test")) {
		t.Fatal("渠道列表泄露了 Key")
	}

	// 流式对话
	code, b = call("POST", "/chats/"+chat.ID+"/messages", tp.AccessToken, map[string]string{"text": "你好", "model": "demo"})
	if code != 200 {
		t.Fatalf("send: %d %s", code, b)
	}
	s := string(b)
	for _, want := range []string{"event: message.start", "event: delta.reasoning", `"text":"你"`, `"text":"好"`, "event: usage", `"status":"done"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("SSE 缺少 %q:\n%s", want, s)
		}
	}
	_, b = call("GET", "/chats/"+chat.ID, tp.AccessToken, nil)
	var got struct {
		Title    string
		Messages []struct {
			Role    string
			Content struct{ Text string }
		}
	}
	_ = json.Unmarshal(b, &got)
	if len(got.Messages) != 2 || got.Messages[1].Content.Text != "你好" || got.Title != "你好" {
		t.Fatalf("消息未正确保存: %s", b)
	}

	// ---------- M2：计费、兑换码、套餐、审计 ----------
	if code, b = call("PUT", "/platform/settings/registration", tp.AccessToken, "open"); code != 204 {
		t.Fatalf("设置注册策略: %d %s", code, b)
	}
	code, b = call("POST", "/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("开放注册后应成功: %d %s", code, b)
	}
	var user tokenPair
	_ = json.Unmarshal(b, &user)
	_, b = call("GET", "/platform/channels", tp.AccessToken, nil)
	var chs struct {
		Data []struct{ Models []struct{ ID string } }
	}
	_ = json.Unmarshal(b, &chs)
	modelID := chs.Data[0].Models[0].ID
	if code, b = call("PATCH", "/platform/models/"+modelID, tp.AccessToken, map[string]any{"inputPrice": 200, "outputPrice": 200}); code != 204 {
		t.Fatalf("定价: %d %s", code, b)
	}
	_, b = call("POST", "/chats", user.AccessToken, map[string]any{})
	var chatB struct{ ID string }
	_ = json.Unmarshal(b, &chatB)
	if code, _ = call("POST", "/chats/"+chatB.ID+"/messages", user.AccessToken, map[string]string{"text": "hi", "model": "demo"}); code != 402 {
		t.Fatalf("无积分应 402，得到 %d", code)
	}
	// 非管理员不能进管理接口
	if code, _ = call("GET", "/platform/users", user.AccessToken, nil); code != 403 {
		t.Fatalf("普通用户访问管理接口应 403，得到 %d", code)
	}
	// 积分码
	code, b = call("POST", "/platform/redeem-batches", tp.AccessToken, map[string]any{"name": "t", "type": "credits", "credits": 100, "count": 2, "prefix": "TST"})
	if code != 201 {
		t.Fatalf("批次: %d %s", code, b)
	}
	var batch struct {
		ID    string
		Codes []string
	}
	_ = json.Unmarshal(b, &batch)
	if len(batch.Codes) != 2 || !strings.HasPrefix(batch.Codes[0], "TST-") {
		t.Fatalf("兑换码格式不对: %v", batch.Codes)
	}
	if code, _ = call("POST", "/redeem", user.AccessToken, map[string]string{"code": "NOPE"}); code != 404 {
		t.Fatalf("无效码应 404，得到 %d", code)
	}
	if code, b = call("POST", "/redeem", user.AccessToken, map[string]string{"code": strings.ToLower(batch.Codes[0])}); code != 200 || !bytes.Contains(b, []byte(`"balance":100`)) {
		t.Fatalf("兑换: %d %s", code, b)
	}
	if code, _ = call("POST", "/redeem", user.AccessToken, map[string]string{"code": batch.Codes[0]}); code != 409 && code != 410 {
		t.Fatalf("重复兑换应被拒绝，得到 %d", code)
	}
	// 扣费：3 输入 + 2 输出 tokens，价格 1/2 每千 → 至少 1 积分
	code, b = call("POST", "/chats/"+chatB.ID+"/messages", user.AccessToken, map[string]string{"text": "hi", "model": "demo"})
	if code != 200 || !bytes.Contains(b, []byte(`"credits":1`)) || !bytes.Contains(b, []byte(`"balance":99`)) {
		t.Fatalf("扣费: %d %s", code, b)
	}
	// 套餐码：套餐含积分并限定模型
	code, b = call("POST", "/platform/plans", tp.AccessToken, map[string]any{"name": "基础", "creditsPerCycle": 50, "cycleDays": 30, "allowedModels": []string{"other"}})
	if code != 201 {
		t.Fatalf("套餐: %d %s", code, b)
	}
	var plan struct{ ID string }
	_ = json.Unmarshal(b, &plan)
	_, b = call("POST", "/platform/redeem-batches", tp.AccessToken, map[string]any{"name": "p", "type": "plan", "planId": plan.ID, "planDays": 30, "count": 1})
	var pb struct{ Codes []string }
	_ = json.Unmarshal(b, &pb)
	if code, b = call("POST", "/redeem", user.AccessToken, map[string]string{"code": pb.Codes[0]}); code != 200 || !bytes.Contains(b, []byte(`"balance":149`)) {
		t.Fatalf("套餐兑换: %d %s", code, b)
	}
	if code, _ = call("POST", "/chats/"+chatB.ID+"/messages", user.AccessToken, map[string]string{"text": "x", "model": "demo"}); code != 403 {
		t.Fatalf("套餐不含该模型应 403，得到 %d", code)
	}
	// 停用批次后第二个码失效
	call("POST", "/platform/redeem-batches/"+batch.ID+"/disable", tp.AccessToken, nil)
	if code, _ = call("POST", "/redeem", tp.AccessToken, map[string]string{"code": batch.Codes[1]}); code != 410 {
		t.Fatalf("停用后应 410，得到 %d", code)
	}
	// 审计与总览
	if _, b = call("GET", "/platform/audit", tp.AccessToken, nil); !bytes.Contains(b, []byte("redeem.batch_create")) || !bytes.Contains(b, []byte("model.update")) {
		t.Fatalf("审计缺少记录: %s", b)
	}
	if code, b = call("GET", "/platform/stats", tp.AccessToken, nil); code != 200 || !bytes.Contains(b, []byte(`"users":2`)) {
		t.Fatalf("stats: %d %s", code, b)
	}

	// ---------- 团队组织、角色、邀请、限频 ----------
	code, b = call("POST", "/platform/orgs", tp.AccessToken, map[string]string{"name": "团队A", "ownerEmail": "a@x.com"})
	if code != 201 {
		t.Fatalf("创建组织: %d %s", code, b)
	}
	var org struct{ ID string }
	_ = json.Unmarshal(b, &org)
	_, b = call("GET", "/orgs", tp.AccessToken, nil)
	if strings.Count(string(b), `"id"`) != 2 {
		t.Fatalf("应有个人与团队两个组织: %s", b)
	}
	code, b = call("POST", "/auth/switch-org", tp.AccessToken, map[string]string{"refreshToken": tp.RefreshToken, "orgId": org.ID})
	if code != 200 {
		t.Fatalf("切换组织: %d %s", code, b)
	}
	var teamTok tokenPair
	_ = json.Unmarshal(b, &teamTok)
	(&env{t: t, s: &Server{Deps: Deps{DB: pool}}}).giveTeam(t, org.ID, 10, 30)
	// 邀请：先发一个不限邮箱的邀请，b 接受
	code, b = call("POST", "/console/invitations", teamTok.AccessToken, map[string]any{"roleId": roleMember})
	if code != 201 {
		t.Fatalf("邀请: %d %s", code, b)
	}
	var inv struct{ Token string }
	_ = json.Unmarshal(b, &inv)
	if code, b = call("POST", "/invitations/accept", user.AccessToken, map[string]string{"token": inv.Token}); code != 200 {
		t.Fatalf("接受邀请: %d %s", code, b)
	}
	if code, _ = call("POST", "/invitations/accept", user.AccessToken, map[string]string{"token": inv.Token}); code != 400 {
		t.Fatalf("邀请不能重复使用，得到 %d", code)
	}
	// 自定义角色：只读用量
	code, b = call("POST", "/console/roles", teamTok.AccessToken, map[string]any{"name": "财务", "permissions": []string{"usage:read"}})
	if code != 201 {
		t.Fatalf("创建角色: %d %s", code, b)
	}
	var role struct{ ID string }
	_ = json.Unmarshal(b, &role)
	if code, _ = call("POST", "/console/roles", teamTok.AccessToken, map[string]any{"name": "x", "permissions": []string{"nope"}}); code != 400 {
		t.Fatalf("未知权限应 400，得到 %d", code)
	}
	var me2 struct{ ID string }
	_, b = call("GET", "/console/members", teamTok.AccessToken, nil)
	var mem struct {
		Data []struct{ UserID, Email string }
	}
	_ = json.Unmarshal(b, &mem)
	for _, m := range mem.Data {
		if m.Email == "b@x.com" {
			me2.ID = m.UserID
		}
	}
	if code, b = call("PATCH", "/console/members/"+me2.ID, teamTok.AccessToken, map[string]any{"roleId": role.ID}); code != 204 {
		t.Fatalf("改角色: %d %s", code, b)
	}
	// b 切到团队组织：有 usage:read 无 member:write
	code, b = call("POST", "/auth/switch-org", user.AccessToken, map[string]string{"refreshToken": user.RefreshToken, "orgId": org.ID})
	var bTeam tokenPair
	_ = json.Unmarshal(b, &bTeam)
	if code != 200 {
		t.Fatalf("b 切换: %d %s", code, b)
	}
	if code, _ = call("GET", "/console/usage", bTeam.AccessToken, nil); code != 200 {
		t.Fatalf("财务角色应能看用量，得到 %d", code)
	}
	if code, _ = call("GET", "/console/members", bTeam.AccessToken, nil); code != 403 {
		t.Fatalf("财务角色不应看成员，得到 %d", code)
	}
	// 最后一位所有者不能被降级
	var aID string
	for _, m := range mem.Data {
		if m.Email == "a@x.com" {
			aID = m.UserID
		}
	}
	if code, _ = call("PATCH", "/console/members/"+aID, teamTok.AccessToken, map[string]any{"roleId": roleMember}); code != 409 {
		t.Fatalf("最后一位所有者不能降级，得到 %d", code)
	}
	// 关闭注册后，凭邀请仍可注册
	call("PUT", "/platform/settings/registration", tp.AccessToken, "closed")
	_, b = call("POST", "/console/invitations", teamTok.AccessToken, map[string]any{"email": "c@x.com"})
	var inv2 struct{ Token string }
	_ = json.Unmarshal(b, &inv2)
	if code, _ = call("POST", "/auth/register", "", map[string]string{"email": "d@x.com", "password": "password1"}); code != 403 {
		t.Fatalf("关闭注册应 403，得到 %d", code)
	}
	if code, _ = call("POST", "/auth/register", "", map[string]string{"email": "d@x.com", "password": "password1", "inviteToken": inv2.Token}); code != 400 {
		t.Fatalf("邮箱不匹配的邀请应 400，得到 %d", code)
	}
	if code, b = call("POST", "/auth/register", "", map[string]string{"email": "c@x.com", "password": "password1", "inviteToken": inv2.Token}); code != 201 {
		t.Fatalf("凭邀请注册: %d %s", code, b)
	}
	var cTok tokenPair
	_ = json.Unmarshal(b, &cTok)
	if code, b = call("GET", "/orgs", cTok.AccessToken, nil); !bytes.Contains(b, []byte(`"active":true`)) || !bytes.Contains(b, []byte("团队A")) {
		t.Fatalf("受邀用户应默认进入团队组织: %d %s", code, b)
	}
	// 限频：套餐 rpm=1
	code, b = call("POST", "/platform/plans", tp.AccessToken, map[string]any{"name": "限速", "creditsPerCycle": 500, "rateLimitRpm": 1})
	var rp struct{ ID string }
	_ = json.Unmarshal(b, &rp)
	_, b = call("POST", "/platform/redeem-batches", tp.AccessToken, map[string]any{"name": "r", "type": "plan", "planId": rp.ID, "planDays": 90, "count": 1})
	var rb struct{ Codes []string }
	_ = json.Unmarshal(b, &rb)
	call("POST", "/redeem", user.AccessToken, map[string]string{"code": rb.Codes[0]})
	_, b = call("POST", "/chats", user.AccessToken, map[string]any{})
	var chatC struct{ ID string }
	_ = json.Unmarshal(b, &chatC)
	if code, _ = call("POST", "/chats/"+chatC.ID+"/messages", user.AccessToken, map[string]string{"text": "1", "model": "demo"}); code != 200 {
		t.Fatalf("第一次应放行，得到 %d", code)
	}
	if code, _ = call("POST", "/chats/"+chatC.ID+"/messages", user.AccessToken, map[string]string{"text": "2", "model": "demo"}); code != 429 {
		t.Fatalf("第二次应被限频 429，得到 %d", code)
	}
	if _, b = call("GET", "/console/audit", teamTok.AccessToken, nil); !bytes.Contains(b, []byte("invite.create")) {
		t.Fatalf("组织审计缺记录: %s", b)
	}
}
