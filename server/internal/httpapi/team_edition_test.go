package httpapi

// Team 版：席位、两种额度方式、个人与团队分开计量、到期锁定、订单重复发放与撤销、兑换码并发，
// 以及测试报告里的四个问题（所有者权限、邀请计次、个人空间拉人、公开链接失效）。
import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ---------- 辅助 ----------

func (e *env) teamPlan(t *testing.T, set string) string {
	t.Helper()
	var id string
	e.sql(t, `INSERT INTO plans (name, slug, audience, seat_min, seat_max, seat_price, tier) SELECT 'Team','team','team',1,200,3000,2 WHERE NOT EXISTS (SELECT 1 FROM plans WHERE slug='team')`)
	if err := e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM plans WHERE slug='team'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if set != "" {
		e.sql(t, `UPDATE plans SET `+set+` WHERE id=$1`, id)
	}
	return id
}

// giveTeam 给团队开通 days 天。
func (e *env) giveTeam(t *testing.T, orgID string, seats, days int) {
	t.Helper()
	pid := e.teamPlan(t, "")
	e.inTx(t, func(tx pgx.Tx) error {
		_, err := e.s.startPeriod(t.Context(), tx, periodIn{OrgID: orgID, PlanID: pid, Seats: seats, Days: days, Source: "admin"})
		return err
	})
}

func (e *env) sql(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.s.DB.Exec(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) num(t *testing.T, q string, args ...any) (n int) {
	t.Helper()
	if err := e.s.DB.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return
}

func (e *env) inTx(t *testing.T, fn func(tx pgx.Tx) error) error {
	t.Helper()
	tx, err := e.s.DB.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(context.Background())
}

type teamT struct {
	*env
	t    *testing.T
	up   string
	root *teamUser
	boss *teamUser
	org  string
}

func (x *teamT) user(email, invite string) *teamUser {
	x.t.Helper()
	code, b := x.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1", "inviteToken": invite})
	if code != 201 {
		x.t.Fatalf("注册 %s: %d %s", email, code, b)
	}
	tp := jsonOf[tokenPair](b)
	return &teamUser{t: x.t, e: x.env, email: email, tok: tp.AccessToken, refresh: tp.RefreshToken}
}

func (u *teamUser) id() string {
	return jsonOf[idOnly](u.must(200, "GET", "/me", nil)).ID
}

// want 断言状态码与错误码。
func (u *teamUser) want(status int, code, method, path string, body any) []byte {
	u.t.Helper()
	c, b := u.e.call(method, api5+path, u.tok, body)
	wantErr(u.t, u.email+" "+method+" "+path, c, b, status, code)
	return b
}

// newTeamT：平台管理员 root、团队所有者 boss（已切到团队空间）。seats=0 表示不开通套餐。
func newTeamT(t *testing.T, seats int) *teamT {
	e, up := newEnv(t)
	x := &teamT{env: e, t: t, up: up}
	x.root = x.user("root@t.test", "")
	x.boss = x.user("boss@t.test", "")
	x.org = jsonOf[idOnly](x.boss.must(201, "POST", "/orgs", map[string]string{"name": "研发"})).ID
	x.boss.switchOrg(x.org)
	if seats > 0 {
		x.giveTeam(t, x.org, seats, 30)
	}
	return x
}

func (x *teamT) link(uses int, role string) string {
	x.t.Helper()
	return jsonOf[struct{ Token string }](x.boss.must(201, "POST", "/console/invitations", map[string]any{"maxUses": uses, "roleId": role})).Token
}

// join：注册并经邀请加入，切到团队空间。
func (x *teamT) join(email, role string) *teamUser {
	x.t.Helper()
	return x.user(email, x.link(1, role))
}

func (x *teamT) members() int {
	return x.num(x.t, `SELECT count(*) FROM org_members WHERE org_id=$1 AND status='active'`, x.org)
}

func (x *teamT) model() {
	x.t.Helper()
	ch := jsonOf[idOnly](x.root.must(201, "POST", "/platform/channels", map[string]any{"name": "c", "baseUrl": x.up, "keys": []string{"sk-test"}}))
	x.root.must(201, "POST", "/platform/models", map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})
}

func (x *teamT) usage(uid, org string, micro int64, team bool) {
	x.t.Helper()
	x.sql(x.t, `INSERT INTO usage_records (org_id, user_id, model_slug, status, cost_micro, team_usage) VALUES ($1,$2,'demo','ok',$3,$4)`, org, uid, micro, team)
}

func at(m map[string]any, path string) any {
	var v any = m
	for _, k := range strings.Split(path, ".") {
		mm, _ := v.(map[string]any)
		v = mm[k]
	}
	return v
}

func (u *teamUser) get(path string) map[string]any {
	u.t.Helper()
	return jsonOf[map[string]any](u.must(200, "GET", path, nil))
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s: 得到 %v，期望 %v", what, got, want)
	}
}

// ---------- 四个问题 ----------

// P1-1：管理员不能把自己提为所有者，也不能动所有者；始终至少一位所有者；移交要确认。
func TestTeamOwnerRules(t *testing.T) {
	x := newTeamT(t, 10)
	admin, member := x.join("admin@t.test", roleAdmin), x.join("m@t.test", roleMember)
	bossID, adminID, memID := x.boss.id(), admin.id(), member.id()
	patch := func(u *teamUser, status int, code, target string, body map[string]any) {
		t.Helper()
		u.want(status, code, "PATCH", "/console/members/"+target, body)
	}
	patch(admin, 403, "member.owner_only", adminID, map[string]any{"roleId": roleOwner, "confirm": true})
	patch(admin, 403, "member.owner_only", memID, map[string]any{"roleId": roleOwner, "confirm": true})
	patch(admin, 403, "member.owner_only", bossID, map[string]any{"roleId": roleMember})
	patch(admin, 403, "member.owner_only", bossID, map[string]any{"status": "disabled"})
	patch(admin, 403, "member.self_role", adminID, map[string]any{"roleId": roleMember})
	admin.want(403, "member.owner_only", "DELETE", "/console/members/"+bossID, nil)
	admin.want(403, "auth.forbidden", "POST", "/console/org/transfer-owner", map[string]any{"targetUserId": adminID, "confirm": true})
	if c, _ := x.call("DELETE", api5+"/console/org", admin.tok, map[string]string{"confirmName": "研发"}); c != 403 {
		t.Fatalf("管理员不能解散团队: %d", c)
	}
	// 自定义角色不能带自己没有的权限
	hr := jsonOf[idOnly](x.boss.must(201, "POST", "/console/roles", map[string]any{"name": "人事", "permissions": []string{"member:read", "member:write", "role:write"}})).ID
	lead := x.join("lead@t.test", hr)
	lead.want(403, "role.beyond_own", "POST", "/console/roles", map[string]any{"name": "x", "permissions": []string{permBillingManage}})
	lead.want(403, "role.beyond_own", "PATCH", "/console/roles/"+hr, map[string]any{"permissions": []string{"member:write", permBillingManage}})
	patch(lead, 403, "role.beyond_own", memID, map[string]any{"roleId": roleAdmin})
	patch(lead, 403, "role.beyond_own", adminID, map[string]any{"status": "disabled"})
	// 普通成员什么都改不了
	if c, _ := x.call("PATCH", api5+"/console/members/"+memID, member.tok, map[string]any{"roleId": roleAdmin}); c != 403 {
		t.Fatalf("成员不能改角色: %d", c)
	}
	// 所有者：最后一位不能降级、停用、移除、退出
	patch(x.boss, 409, "member.last_owner", bossID, map[string]any{"roleId": roleAdmin})
	patch(x.boss, 409, "member.last_owner", bossID, map[string]any{"status": "disabled"})
	x.boss.want(409, "member.last_owner", "DELETE", "/console/members/"+bossID, nil)
	x.boss.want(409, "member.last_owner", "POST", "/orgs/"+x.org+"/leave", nil)
	// 授予所有者与移交都要确认
	patch(x.boss, 400, "member.confirm_required", adminID, map[string]any{"roleId": roleOwner})
	x.boss.want(400, "member.confirm_required", "POST", "/console/org/transfer-owner", map[string]any{"targetUserId": adminID})
	x.boss.must(204, "POST", "/console/org/transfer-owner", map[string]any{"targetUserId": adminID, "confirm": true})
	eq(t, "所有者数", x.num(t, `SELECT count(*) FROM org_members WHERE org_id=$1 AND role_id=$2`, x.org, roleOwner), 1)
	patch(x.boss, 403, "member.owner_only", adminID, map[string]any{"roleId": roleMember})

	// 两位所有者同时互相降级：至少留下一位
	admin.must(204, "PATCH", "/console/members/"+bossID, map[string]any{"roleId": roleOwner, "confirm": true})
	var wg sync.WaitGroup
	for _, p := range [][2]string{{x.boss.tok, adminID}, {admin.tok, bossID}} {
		wg.Go(func() { x.call("PATCH", api5+"/console/members/"+p[1], p[0], map[string]any{"roleId": roleMember}) })
	}
	wg.Wait()
	if n := x.num(t, `SELECT count(*) FROM org_members WHERE org_id=$1 AND role_id=$2 AND status='active'`, x.org, roleOwner); n < 1 {
		t.Fatal("团队没有所有者了")
	}
}

// P1-2：多次链接对新注册与已有账号都恰好计一次，并发时不超过上限；到期即停。
func TestTeamInviteCounting(t *testing.T) {
	x := newTeamT(t, 50)
	uses := func(tok string) int {
		return x.num(t, `SELECT use_count FROM invitations WHERE token_hash=encode(sha256($1::bytea),'hex')`, []byte(tok))
	}
	tok := x.link(3, roleMember)
	x.user("n1@t.test", tok)
	old := x.user("old@t.test", "")
	old.must(200, "POST", "/invitations/accept", map[string]string{"token": tok})
	old.must(200, "POST", "/invitations/accept", map[string]string{"token": tok}) // 已是成员：不再计次
	eq(t, "使用次数", uses(tok), 2)
	x.user("n2@t.test", tok)
	eq(t, "使用次数", uses(tok), 3)
	c, b := x.call("POST", api5+"/auth/register", "", map[string]string{"email": "n3@t.test", "password": "password1", "inviteToken": tok})
	wantErr(t, "用尽后注册", c, b, 400, "invite.invalid")
	eq(t, "失败的注册不留账号", x.num(t, `SELECT count(*) FROM users WHERE email='n3@t.test'`), 0)

	// 不限次
	inf := x.link(0, roleMember)
	x.user("i1@t.test", inf)
	x.user("i2@t.test", inf)
	eq(t, "不限次也计数", uses(inf), 2)

	// 并发：上限 3，四个新注册与四个已有账号同时使用
	race := x.link(3, roleMember)
	olds := []*teamUser{}
	for i := range 4 {
		olds = append(olds, x.user(fmt.Sprintf("ro%d@t.test", i), ""))
	}
	before := x.members()
	var wg sync.WaitGroup
	for i, u := range olds {
		wg.Go(func() { x.call("POST", api5+"/invitations/accept", u.tok, map[string]string{"token": race}) })
		wg.Go(func() {
			x.call("POST", api5+"/auth/register", "", map[string]string{"email": fmt.Sprintf("rn%d@t.test", i), "password": "password1", "inviteToken": race})
		})
	}
	wg.Wait()
	eq(t, "并发加入人数", x.members()-before, 3)
	eq(t, "并发计次", uses(race), 3)

	exp := x.link(5, roleMember)
	x.sql(t, `UPDATE invitations SET expires_at=now()-interval '1 minute' WHERE token_hash=encode(sha256($1::bytea),'hex')`, []byte(exp))
	c, b = x.call("POST", api5+"/auth/register", "", map[string]string{"email": "late@t.test", "password": "password1", "inviteToken": exp})
	wantErr(t, "过期注册", c, b, 400, "invite.invalid")
	old.want(400, "invite.invalid", "POST", "/invitations/accept", map[string]string{"token": exp})
}

// P2-4：个人空间不能增加成员；以前被拉进去的人可以退出，主人可以移除。
func TestPersonalSpaceNoMembers(t *testing.T) {
	x := newTeamT(t, 5)
	amy, bob := x.user("amy@t.test", ""), x.user("bob@t.test", "")
	amy.want(400, "team.required", "POST", "/console/members", map[string]any{"email": "bob@t.test"})
	amy.want(400, "team.required", "POST", "/console/invitations", map[string]any{})
	org := jsonOf[map[string]any](amy.must(200, "GET", "/me", nil))["orgId"].(string)
	// 旧数据里的邀请也不能再用
	x.sql(t, `INSERT INTO invitations (org_id,token_hash,role_id,created_by,expires_at,max_uses) VALUES ($1,encode(sha256('oldtok'::bytea),'hex'),$2,$3,now()+interval '1 day',0)`, org, roleMember, amy.id())
	bob.want(400, "invite.invalid", "POST", "/invitations/accept", map[string]string{"token": "oldtok"})
	c, b := x.call("POST", api5+"/auth/register", "", map[string]string{"email": "c@t.test", "password": "password1", "inviteToken": "oldtok"})
	wantErr(t, "旧邀请注册", c, b, 400, "invite.invalid")
	// 旧数据里已被拉入的人
	add := func() { x.sql(t, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, org, bob.id(), roleMember) }
	add()
	bob.must(200, "POST", "/orgs/"+org+"/leave", nil)
	add()
	amy.must(204, "DELETE", "/console/members/"+bob.id(), nil)
	eq(t, "只剩主人", x.num(t, `SELECT count(*) FROM org_members WHERE org_id=$1`, org), 1)
	amy.want(400, "org.personal", "POST", "/orgs/"+org+"/leave", nil)
}

// P2-3：成员被移除或停用后，他建的团队对话公开链接立即失效。
func TestTeamPublicLinkAfterRemoval(t *testing.T) {
	x := newTeamT(t, 5)
	x.model()
	u := x.join("w@t.test", roleMember)
	chat := jsonOf[idOnly](u.must(201, "POST", "/chats", map[string]string{"model": "demo"})).ID
	u.must(200, "POST", "/chats/"+chat+"/messages", map[string]string{"text": "团队机密", "model": "demo"})
	share := u.must(201, "POST", "/chats/"+chat+"/shares", map[string]any{})
	tok, _ := jsonOf[map[string]any](share)["token"].(string)
	if tok == "" {
		t.Fatalf("分享返回: %s", share)
	}
	open := func() int { c, _ := x.call("GET", api5+"/shares/"+tok, "", nil); return c }
	eq(t, "在职时可打开", open(), 200)
	x.boss.must(204, "PATCH", "/console/members/"+u.id(), map[string]any{"status": "disabled"})
	eq(t, "停用后", open(), 404)
	x.boss.must(204, "PATCH", "/console/members/"+u.id(), map[string]any{"status": "active"})
	eq(t, "恢复后", open(), 200)
	x.boss.must(204, "DELETE", "/console/members/"+u.id(), nil)
	eq(t, "移除后", open(), 404)
	// 移除后旧令牌也不能再在团队里新建内容（P3-7）
	if c, b := x.call("POST", api5+"/chats", u.tok, map[string]string{"model": "demo"}); c < 400 {
		t.Fatalf("被移除后仍能新建对话: %d %s", c, b)
	}
}

// ---------- 邀请需本人同意 ----------

func TestTeamInviteConsent(t *testing.T) {
	x := newTeamT(t, 3)
	amy := x.user("amy@t.test", "")
	eq(t, "邀请前", x.members(), 1)
	r := jsonOf[map[string]any](x.boss.must(201, "POST", "/console/members", map[string]any{"email": "Amy@t.test", "roleId": roleMember}))
	eq(t, "状态", r["status"], "invited")
	if r["link"] == "" || r["emailSent"] != false {
		t.Fatalf("没配置邮件时应给出可复制的链接: %v", r)
	}
	eq(t, "接受前不是成员", x.members(), 1)
	list := func() []any { return amy.get("/me/invitations")["data"].([]any) }
	if l := list(); len(l) != 1 || l[0].(map[string]any)["orgName"] != "研发" {
		t.Fatalf("本人应看到邀请: %v", l)
	}
	id := list()[0].(map[string]any)["id"].(string)
	x.root.want(404, "invite.not_found", "POST", "/me/invitations/"+id+"/accept", nil)
	amy.must(204, "POST", "/me/invitations/"+id+"/decline", nil)
	eq(t, "拒绝后列表", len(list()), 0)
	amy.want(404, "invite.not_found", "POST", "/me/invitations/"+id+"/accept", nil)
	// 重新发送后可以接受
	r = jsonOf[map[string]any](x.boss.must(200, "POST", "/console/invitations/"+id+"/resend", nil))
	first := r["token"].(string)
	r = jsonOf[map[string]any](x.boss.must(200, "POST", "/console/invitations/"+r["id"].(string)+"/resend", nil))
	amy.want(400, "invite.invalid", "POST", "/invitations/accept", map[string]string{"token": first}) // 旧链接作废
	amy.must(200, "POST", "/me/invitations/"+r["id"].(string)+"/accept", nil)
	eq(t, "接受后", x.members(), 2)
	x.boss.want(409, "member.exists", "POST", "/console/members", map[string]any{"email": "amy@t.test"})
	// 退出后再邀请同样要本人接受
	amy.must(200, "POST", "/orgs/"+x.org+"/leave", nil)
	x.boss.must(201, "POST", "/console/members", map[string]any{"email": "amy@t.test"})
	eq(t, "再次邀请不直接加入", x.members(), 1)
	// 抢注邮箱的人不能不经链接冒领
	x.boss.must(201, "POST", "/console/members", map[string]any{"email": "future@t.test"})
	time.Sleep(10 * time.Millisecond)
	f := x.user("future@t.test", "")
	fid := f.get("/me/invitations")["data"].([]any)[0].(map[string]any)["id"].(string)
	f.want(403, "invite.link_required", "POST", "/me/invitations/"+fid+"/accept", nil)
	// 撤回
	x.boss.must(204, "DELETE", "/console/invitations/"+fid, nil)
	eq(t, "撤回后", len(f.get("/me/invitations")["data"].([]any)), 0)
}

// ---------- 席位 ----------

func TestTeamSeats(t *testing.T) {
	x := newTeamT(t, 3)
	tok := x.link(0, roleMember)
	users := []*teamUser{}
	for i := range 6 {
		users = append(users, x.user(fmt.Sprintf("s%d@t.test", i), ""))
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[string]int{}
	for _, u := range users {
		wg.Go(func() {
			c, b := x.call("POST", api5+"/invitations/accept", u.tok, map[string]string{"token": tok})
			mu.Lock()
			codes[fmt.Sprint(c, " ", errCode(b))]++
			mu.Unlock()
		})
	}
	wg.Wait()
	eq(t, "同时接受只占满席位", x.members(), 3)
	eq(t, "席位已满", codes["409 team.seats_full"], 4)

	// 停用腾出席位；席位被占后不能恢复；移除也腾出席位
	ids := []string{}
	rows, _ := x.s.DB.Query(t.Context(), `SELECT user_id::text FROM org_members WHERE org_id=$1 AND role_id<>$2`, x.org, roleOwner)
	ids, _ = pgx.CollectRows(rows, pgx.RowTo[string])
	x.boss.must(204, "PATCH", "/console/members/"+ids[0], map[string]any{"status": "disabled"})
	n := x.user("later@t.test", tok)
	x.boss.want(409, "team.seats_full", "PATCH", "/console/members/"+ids[0], map[string]any{"status": "active"})
	x.boss.must(204, "DELETE", "/console/members/"+n.id(), nil)
	x.boss.must(204, "PATCH", "/console/members/"+ids[0], map[string]any{"status": "active"})
	eq(t, "恢复后", x.members(), 3)

	// 减少席位：不能低于成员数；从下个周期生效
	x.boss.want(409, "team.seats_below_members", "PATCH", "/team/billing", map[string]any{"nextSeats": 2})
	x.root.want(409, "team.seats_below_members", "PATCH", "/platform/orgs/"+x.org+"/seats", map[string]any{"seats": 2})
	r := jsonOf[map[string]any](x.root.must(200, "PATCH", "/platform/orgs/"+x.org+"/seats", map[string]any{"seats": 6}))
	eq(t, "增加立即生效", at(r, "team.seats.total"), 6)
	r = jsonOf[map[string]any](x.root.must(200, "PATCH", "/platform/orgs/"+x.org+"/seats", map[string]any{"seats": 4}))
	eq(t, "减少下期生效", r["applied"], "next_period")
	eq(t, "本期席位不变", at(r, "team.seats.total"), 6)
	eq(t, "下期席位", at(r, "team.nextSeats"), 4)
	// 平台直接创建团队也检查席位规则，但可以指定首位所有者
	x.root.must(201, "POST", "/platform/orgs", map[string]string{"name": "直建", "ownerEmail": "later@t.test"})
}

// ---------- 额度 ----------

func TestTeamQuotaModes(t *testing.T) {
	x := newTeamT(t, 4)
	x.teamPlan(t, `limit_5h_micro=1000000, limit_7d_micro=10000000`)
	x.sql(t, `INSERT INTO plans (name, slug, is_default, limit_5h_micro) VALUES ('Free','free',true,500000)`)
	a, b := x.join("a@t.test", roleMember), x.join("b@t.test", roleMember)
	aid, bid := a.id(), b.id()
	ctx := t.Context()
	gate := func(uid, org string) *gateErr { return x.s.billGate(ctx, uid, org, 1) }
	var personal string
	_ = x.s.DB.QueryRow(ctx, `SELECT o.id::text FROM organizations o JOIN org_members m ON m.org_id=o.id WHERE m.user_id=$1 AND o.type='personal'`, aid).Scan(&personal)

	// 每人一份：a 用满团队额度，不影响 b，也不影响 a 的个人空间
	x.usage(aid, x.org, 1000000, true)
	ge := gate(aid, x.org)
	if ge == nil || ge.Code != "plan.limit_5h" || ge.Extra["scope"] != "team" || ge.Extra["reason"] != "extra_off" {
		t.Fatalf("a 应被团队额度拦下: %+v", ge)
	}
	if gate(bid, x.org) != nil || gate(aid, personal) != nil {
		t.Fatal("b 与 a 的个人空间不应受影响")
	}
	// 反过来：个人额度用满不影响团队
	x.usage(bid, personal, 600000, false)
	if g := gate(bid, ""); g == nil || g.Extra["scope"] == "team" {
		t.Fatalf("b 的个人额度应已用满: %+v", g)
	}
	if gate(bid, x.org) != nil {
		t.Fatal("个人用量不应算进团队")
	}
	// 共用：1.0 × 4 席，已有用量照算
	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"quotaMode": "shared"})
	if gate(aid, x.org) != nil {
		t.Fatal("切换为共用后应立即可用")
	}
	eq(t, "共用窗口已用", at(b.get("/team/home"), "quota.windows.fiveHour.usedAmount"), 1)
	eq(t, "共用窗口上限", at(b.get("/team/home"), "quota.windows.fiveHour.limitAmount"), 4)
	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"sharedMemberPercent": 25})
	if ge = gate(aid, x.org); ge == nil || ge.Extra["memberShare"] != true {
		t.Fatalf("a 已到个人占比上限: %+v", ge)
	}
	if gate(bid, x.org) != nil {
		t.Fatal("b 未到占比上限")
	}
	x.usage(bid, x.org, 900000, true)
	x.usage(x.boss.id(), x.org, 2100000, true)
	if ge = gate(bid, x.org); ge == nil || ge.Extra["memberShare"] != false {
		t.Fatalf("全队额度用完: %+v", ge)
	}

	// 额外用量：未开启、额度为 0、有额度、到月上限
	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"extraEnabled": true, "sharedMemberPercent": nil})
	if ge = gate(bid, x.org); ge == nil || ge.Extra["reason"] != "credit_empty" {
		t.Fatalf("团队额度为 0: %+v", ge)
	}
	if ge.Status != 429 {
		t.Fatalf("状态码: %d", ge.Status)
	}
	x.root.must(200, "POST", "/platform/orgs/"+x.org+"/credits", map[string]any{"amountDelta": 5, "note": "赠送"})
	if ge = gate(bid, x.org); ge != nil {
		t.Fatalf("有团队额度应放行: %+v", ge)
	}
	if p := x.s.shouldCharge(ctx, bid, x.org); !p.On || p.OrgID != x.org {
		t.Fatalf("应从团队额度扣: %+v", p)
	}
	x.inTx(t, func(tx pgx.Tx) error {
		_, err := x.s.chargeUsage(ctx, tx, payer{On: true, OrgID: x.org}, bid, 2000000, "usage", "chat", "1")
		return err
	})
	eq(t, "个人积分未动", x.num(t, `SELECT count(*) FROM credit_ledger`), 0)
	eq(t, "团队额度", x.boss.get("/team/billing")["creditAmount"], 3)
	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"defaultMemberCapAmount": 2})
	if ge = gate(bid, x.org); ge == nil || ge.Extra["reason"] != "member_cap" {
		t.Fatalf("到默认月上限: %+v", ge)
	}
	x.boss.must(204, "PATCH", "/team/members/"+bid+"/cap", map[string]any{"capAmount": 10})
	if ge = gate(bid, x.org); ge != nil {
		t.Fatalf("单独提高上限后应放行: %+v", ge)
	}
	// 只有所有者能改账单
	a.want(403, "auth.forbidden", "PATCH", "/team/billing", map[string]any{"quotaMode": "member"})
	x.root.want(409, "team.credit_negative", "POST", "/platform/orgs/"+x.org+"/credits", map[string]any{"amountDelta": -100})
	// 用量统计只有数字
	us := x.boss.must(200, "GET", "/team/usage", nil)
	if !strings.Contains(string(us), "b@t.test") || strings.Contains(string(us), "title") {
		t.Fatalf("用量: %s", us)
	}
	a.want(403, "auth.forbidden", "GET", "/team/usage", nil)
}

// 真实对话：在团队空间发言只记团队用量，个人套餐不起作用。
func TestTeamChatCountsSeparately(t *testing.T) {
	x := newTeamT(t, 2)
	x.model()
	x.root.must(204, "PATCH", "/platform/models/"+jsonOf[struct{ Data []idOnly }](x.root.must(200, "GET", "/platform/models", nil)).Data[0].ID, map[string]any{"inputPrice": 100, "outputPrice": 100})
	send := func(u *teamUser, want int) []byte {
		t.Helper()
		id := jsonOf[idOnly](u.must(201, "POST", "/chats", map[string]string{"model": "demo"})).ID
		return u.must(want, "POST", "/chats/"+id+"/messages", map[string]string{"text": "你好", "model": "demo"})
	}
	send(x.boss, 200)
	eq(t, "团队用量", x.num(t, `SELECT count(*) FROM usage_records WHERE team_usage AND org_id=$1`, x.org) > 0, true)
	eq(t, "个人用量", x.num(t, `SELECT count(*) FROM usage_records WHERE NOT team_usage AND user_id=$1`, x.boss.id()), 0)
	personal := x.user("solo@t.test", "")
	x.sql(t, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 9000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=9000000`, personal.id())
	send(personal, 200)
	eq(t, "个人空间记个人用量", x.num(t, `SELECT count(*) FROM usage_records WHERE NOT team_usage AND user_id=$1`, personal.id()) > 0, true)
}

// ---------- 到期与未开通 ----------

func TestTeamLockedAccess(t *testing.T) {
	x := newTeamT(t, 5)
	x.model()
	m := x.join("m@t.test", roleMember)
	chat := jsonOf[idOnly](m.must(201, "POST", "/chats", map[string]string{"model": "demo"})).ID
	m.must(200, "POST", "/chats/"+chat+"/messages", map[string]string{"text": "旧内容", "model": "demo"})
	x.sql(t, `UPDATE org_subscriptions SET starts_at=now()-interval '31 days', ends_at=now()-interval '1 day' WHERE org_id=$1`, x.org)

	// 能看
	for _, p := range []string{"/team", "/team/home", "/team/billing", "/chats", "/chats/" + chat, "/projects", "/assistants", "/team/kbs", "/orgs", "/me/plan"} {
		m.must(200, "GET", p, nil)
	}
	x.boss.must(200, "GET", "/console/members", nil)
	eq(t, "锁定标记", m.get("/team/home")["locked"], true)
	eq(t, "/me/plan 锁定", at(m.get("/me/plan"), "team.locked"), true)
	// 不能新建、共享、上传、邀请、发言
	for _, p := range []struct {
		u    *teamUser
		m, p string
		body any
	}{{m, "POST", "/chats", map[string]string{"model": "demo"}}, {m, "POST", "/chats/" + chat + "/messages", map[string]string{"text": "x", "model": "demo"}},
		{m, "PATCH", "/chats/" + chat, map[string]any{"teamShared": true}}, {x.boss, "POST", "/projects", map[string]any{"name": "p"}},
		{x.boss, "POST", "/assistants", map[string]any{"name": "p"}}, {x.boss, "POST", "/team/kbs", map[string]any{"name": "p"}},
		{x.boss, "POST", "/console/invitations", map[string]any{}}, {x.boss, "POST", "/console/members", map[string]any{"email": "z@t.test"}},
		{m, "POST", "/chats/" + chat + "/shares", map[string]any{}}} {
		p.u.want(403, "team.plan_required", p.m, p.p, p.body)
	}
	if c, b := x.upload(api5+"/files", m.tok, "a.png", "image/png", pngBytes); c != 403 || errCode(b) != codeTeamPlanRequired {
		t.Fatalf("上传: %d %s", c, b)
	}
	// 移除成员、修改账单仍可用；个人空间不受影响
	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"quotaMode": "shared"})
	solo := x.user("solo@t.test", "")
	solo.must(201, "POST", "/chats", map[string]string{"model": "demo"})
	x.boss.must(204, "DELETE", "/console/members/"+m.id(), nil)
	eq(t, "内容没有删除", x.num(t, `SELECT count(*) FROM chats WHERE id=$1`, chat), 1)
	// 续上之后恢复
	x.giveTeam(t, x.org, 5, 30)
	x.boss.must(201, "POST", "/projects", map[string]any{"name": "p"})

	// 关闭计费（自部署）：没有套餐也全部开放，不检查席位
	x.sql(t, `DELETE FROM org_subscriptions`)
	x.sql(t, `INSERT INTO settings (key,value) VALUES ('billing','{"disabled":true}') ON CONFLICT (key) DO UPDATE SET value=settings.value || '{"disabled":true}'::jsonb`)
	x.s.invalidateBilling()
	x.boss.must(201, "POST", "/projects", map[string]any{"name": "p2"})
	x.join("free@t.test", roleMember)
	eq(t, "自部署", x.boss.get("/team/billing")["billingDisabled"], true)
	x.boss.want(400, "team.billing_disabled", "POST", "/team/quote", map[string]any{"action": "new", "seats": 3, "planId": "team"})
}

// 新团队默认没有试用；平台设置后每人一次。
func TestTeamTrial(t *testing.T) {
	x := newTeamT(t, 0)
	x.teamPlan(t, "")
	eq(t, "默认无试用", x.boss.get("/team/billing")["locked"], true)
	x.root.must(204, "PUT", "/platform/settings/team", map[string]any{"trialDays": 14, "trialSeats": 5})
	amy := x.user("amy@t.test", "")
	mk := func() map[string]any {
		id := jsonOf[idOnly](amy.must(201, "POST", "/orgs", map[string]string{"name": "T"})).ID
		return x.s.teamBillingJSON(t.Context(), id)
	}
	if b := mk(); b["locked"] != false || at(b, "period.source") != "trial" || at(b, "seats.total") != 5 {
		t.Fatalf("试用: %v", b)
	}
	eq(t, "第二个团队没有试用", mk()["locked"], true)
}

// ---------- 订单：报价、发放、撤销 ----------

func teamOrder(x *teamT, id, action string, seats int, q *OrderQuote) FrozenOrder {
	return FrozenOrder{OrderID: id, BuyerID: x.boss.id(), OutTradeNo: "T" + id[:4], TeamID: x.org, PlanID: q.PlanID, Action: action, Seats: seats,
		PeriodStart: q.PeriodStart, PeriodEnd: q.PeriodEnd, Data: q.Data}
}

func TestTeamOrders(t *testing.T) {
	x := newTeamT(t, 0)
	pid := x.teamPlan(t, "seat_min=2, seat_max=10")
	ctx, bossID := t.Context(), x.boss.id()
	h := teamOrderHandler{x.s}
	quote := func(action string, seats int) *OrderQuote {
		t.Helper()
		q, err := h.Quote(ctx, OrderQuoteIn{BuyerID: bossID, PlanID: pid, TeamID: x.org, Action: action, Seats: seats})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return q
	}
	apply := func(o FrozenOrder) (eff *OrderEffect, err error) {
		err = x.inTx(t, func(tx pgx.Tx) (e error) { eff, e = h.Apply(ctx, tx, o); return })
		return
	}
	reverse := func(o FrozenOrder) error {
		return x.inTx(t, func(tx pgx.Tx) error { _, e := h.Reverse(ctx, tx, o, "退款"); return e })
	}
	ok := func(o FrozenOrder) *OrderEffect {
		t.Helper()
		eff, err := apply(o)
		if err != nil {
			t.Fatal(err)
		}
		return eff
	}
	state := func() (*teamPeriodInfo, int) {
		p, err := x.s.teamPeriod(ctx, x.s.DB, x.org)
		if err != nil {
			t.Fatal(err)
		}
		if p == nil {
			return nil, 0
		}
		return p, int(time.Until(p.ChainEnd).Hours()/24 + 0.5)
	}
	u := func(n int) string { return fmt.Sprintf("%08d-0000-4000-8000-000000000000", n) }

	// 报价校验
	for _, bad := range []struct {
		in   OrderQuoteIn
		code string
	}{{OrderQuoteIn{BuyerID: bossID, PlanID: pid, TeamID: x.org, Action: "new", Seats: 1}, "team.seats_range"},
		{OrderQuoteIn{BuyerID: bossID, PlanID: pid, TeamID: x.org, Action: "new", Seats: 11}, "team.seats_range"},
		{OrderQuoteIn{BuyerID: bossID, PlanID: pid, TeamID: x.org, Action: "add_seats", Seats: 1}, codeTeamPlanRequired},
		{OrderQuoteIn{BuyerID: x.root.id(), PlanID: pid, TeamID: x.org, Action: "new", Seats: 3}, "org.not_member"}} {
		if _, err := h.Quote(ctx, bad.in); err == nil || err.(*teamErr).Code != bad.code {
			t.Fatalf("%+v: %v", bad.in, err)
		}
	}
	q := quote("new", 3)
	eq(t, "金额", q.AmountCents, 9000)
	o1 := teamOrder(x, u(1), "new", 3, q)
	e1 := ok(o1)
	e2 := ok(o1) // 重复回调
	eq(t, "重复发放返回同样内容", e2.Text, e1.Text)
	p, days := state()
	eq(t, "席位", p.Seats, 3)
	eq(t, "天数", days, 30)
	if _, err := h.Quote(ctx, OrderQuoteIn{BuyerID: bossID, PlanID: pid, TeamID: x.org, Action: "new", Seats: 3}); err == nil || err.(*teamErr).Code != "team.plan_active" {
		t.Fatalf("生效中不能重新开通: %v", err)
	}
	// 加席位：按剩余时间收费，到期时间跟套餐一致
	qa := quote("add_seats", 2)
	if qa.AmountCents < 5990 || qa.AmountCents > 6000 || qa.PeriodEnd == nil {
		t.Fatalf("加席位报价: %+v", qa)
	}
	o2 := teamOrder(x, u(2), "add_seats", 2, qa)
	ok(o2)
	ok(o2)
	p, _ = state()
	eq(t, "加席位后", p.Seats, 5)
	// 续费接在后面
	o3 := teamOrder(x, u(3), "renew", 4, quote("renew", 4))
	ok(o3)
	p, days = state()
	eq(t, "续费后天数", days, 60)
	eq(t, "本期席位不变", p.Seats, 5)
	// 撤销加席位（重复调用只撤一次）
	for range 2 {
		if err := reverse(o2); err != nil {
			t.Fatal(err)
		}
	}
	p, days = state()
	eq(t, "撤销加席位", p.Seats, 3)
	eq(t, "天数不变", days, 60)
	// 撤销第一笔：后面的续费提前生效，天数只少第一笔的
	for range 2 {
		if err := reverse(o1); err != nil {
			t.Fatal(err)
		}
	}
	p, days = state()
	if p == nil {
		t.Fatal("续费的时段应提前生效")
	}
	eq(t, "剩余天数", days, 30)
	eq(t, "席位为续费的", p.Seats, 4)
	// 撤销后再发放要人工处理
	var hold OrderHold
	if _, err := apply(o1); !asHold(err, &hold) {
		t.Fatalf("撤销后不能再发放: %v", err)
	}
	// 先撤销后发放
	o4 := teamOrder(x, u(4), "renew", 4, quote("renew", 4))
	if err := reverse(o4); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(o4); !asHold(err, &hold) {
		t.Fatalf("先撤销后发放: %v", err)
	}
	// 同一订单并发发放只算一次；两笔不同订单并发不丢天数
	o5, o6 := teamOrder(x, u(5), "renew", 4, quote("renew", 4)), teamOrder(x, u(6), "renew", 4, quote("renew", 4))
	var wg sync.WaitGroup
	for _, o := range []FrozenOrder{o5, o5, o6, o6} {
		wg.Go(func() {
			if _, err := apply(o); err != nil { // 并发时的唯一约束冲突会由支付侧重试
				_, _ = apply(o)
			}
		})
	}
	wg.Wait()
	_, days = state()
	eq(t, "并发续费", days, 90)
	// 到期后才付款的加席位
	o7 := teamOrder(x, u(7), "add_seats", 1, quote("add_seats", 1))
	past := time.Now().Add(-time.Hour)
	o7.PeriodEnd = &past
	if _, err := apply(o7); !asHold(err, &hold) {
		t.Fatalf("到期的加席位: %v", err)
	}
	// 发放后团队解散：撤销不报错
	x.boss.must(200, "DELETE", "/console/org", map[string]string{"confirmName": "研发"})
	if err := reverse(o5); err != nil {
		t.Fatalf("解散后撤销: %v", err)
	}
	if _, err := apply(teamOrder(x, u(8), "new", 3, q)); !asHold(err, &hold) {
		t.Fatalf("解散后到账: %v", err)
	}
}

func asHold(err error, h *OrderHold) bool {
	v, ok := err.(OrderHold)
	*h = v
	return ok
}

// ---------- 兑换码 ----------

func TestTeamRedeem(t *testing.T) {
	x := newTeamT(t, 0)
	pid := x.teamPlan(t, "")
	batch := jsonOf[struct{ Codes []string }](x.root.must(201, "POST", "/platform/redeem-batches", map[string]any{"name": "t", "type": "team_plan", "planId": pid, "planDays": 30, "seats": 5, "count": 3})).Codes
	x.boss.want(409, "redeem.team_required", "POST", "/redeem", map[string]any{"code": batch[0]})
	stranger := x.user("s@t.test", "")
	stranger.want(403, "org.not_member", "POST", "/redeem", map[string]any{"code": batch[0], "orgId": x.org})
	// 两张同时兑换：两张的天数都要保留
	var wg sync.WaitGroup
	for _, c := range batch[:2] {
		wg.Go(func() {
			if s, b := x.call("POST", api5+"/redeem", x.boss.tok, map[string]any{"code": c, "orgId": x.org}); s != 200 {
				t.Errorf("兑换: %d %s", s, b)
			}
		})
	}
	wg.Wait()
	p, _ := x.s.teamPeriod(t.Context(), x.s.DB, x.org)
	if p == nil {
		t.Fatal("没有开通")
	}
	eq(t, "两张 30 天", int(time.Until(p.ChainEnd).Hours()/24+0.5), 60)
	eq(t, "席位不叠加", p.Seats, 5)
	if s, _ := x.call("POST", api5+"/redeem", x.boss.tok, map[string]any{"code": batch[0], "orgId": x.org}); s < 400 {
		t.Fatal("同一张码不能用两次")
	}
	// 个人码不能用到团队；个人套餐列表里没有团队套餐
	per := jsonOf[idOnly](x.root.must(201, "POST", "/platform/plans", map[string]any{"name": "Plus"})).ID
	pc := jsonOf[struct{ Codes []string }](x.root.must(201, "POST", "/platform/redeem-batches", map[string]any{"name": "p", "type": "plan", "planId": per, "planDays": 30, "count": 1})).Codes
	x.boss.want(409, "redeem.personal_only", "POST", "/redeem", map[string]any{"code": pc[0], "orgId": x.org})
	if c, b := x.call("POST", api5+"/platform/redeem-batches", x.root.tok, map[string]any{"name": "p", "type": "plan", "planId": pid, "planDays": 30, "count": 1}); c < 400 {
		t.Fatalf("团队套餐不能做成个人套餐码: %s", b)
	}
	// 团队额度码
	cc := jsonOf[struct{ Codes []string }](x.root.must(201, "POST", "/platform/redeem-batches", map[string]any{"name": "c", "type": "credits", "amount": 7, "count": 1})).Codes
	x.boss.must(200, "POST", "/redeem", map[string]any{"code": cc[0], "orgId": x.org})
	eq(t, "团队额度", x.boss.get("/team/billing")["creditAmount"], 7)
	eq(t, "个人余额", x.num(t, `SELECT COALESCE(sum(balance_micro),0)::int FROM credit_accounts`), 0)
}

// ---------- 平台管理 ----------

func TestPlatformTeams(t *testing.T) {
	x := newTeamT(t, 0)
	pid := x.teamPlan(t, "seat_min=2, seat_max=50")
	base := "/platform/orgs/" + x.org
	x.root.want(400, "team.seats_range", "POST", base+"/team-plan", map[string]any{"seats": 1, "days": 30})
	r := jsonOf[map[string]any](x.root.must(201, "POST", base+"/team-plan", map[string]any{"seats": 5, "days": 30}))
	first := r["periodId"].(string)
	x.root.must(201, "POST", base+"/team-plan", map[string]any{"planId": pid, "seats": 6, "days": 10})
	d := x.s.teamBillingJSON(t.Context(), x.org)
	eq(t, "当前席位", at(d, "seats.total"), 5)
	// 取消第一段，第二段提前
	r = jsonOf[map[string]any](x.root.must(200, "DELETE", base+"/team-plan/"+first, nil))
	eq(t, "第二段提前", at(r, "seats.total"), 6)
	list := jsonOf[struct{ Data []map[string]any }](x.root.must(200, "GET", "/platform/orgs?state=active&q=研发", nil)).Data
	if len(list) != 1 || list[0]["seats"] != float64(6) || list[0]["plan"] != "Team" {
		t.Fatalf("列表: %v", list)
	}
	eq(t, "到期筛选", len(jsonOf[struct{ Data []map[string]any }](x.root.must(200, "GET", "/platform/orgs?state=expired", nil)).Data), 0)
	x.boss.must(403, "GET", "/platform/orgs", nil)
	// 套餐字段
	np := jsonOf[idOnly](x.root.must(201, "POST", "/platform/plans", map[string]any{"name": "Biz", "audience": "team", "seatMin": 5, "seatMax": 20, "seatPriceCents": 9900, "billingPeriod": "year"})).ID
	raw := string(x.root.must(200, "GET", "/platform/plans", nil))
	for _, k := range []string{`"audience":"team"`, `"seatPriceCents":9900`, `"billingPeriod":"year"`, `"seatMin":5`} {
		if !strings.Contains(raw, k) {
			t.Fatalf("套餐缺少 %s: %s", k, raw)
		}
	}
	if c, _ := x.call("PATCH", api5+"/platform/plans/"+np, x.root.tok, map[string]any{"isDefault": true}); c < 400 {
		t.Fatal("团队套餐不能设为默认")
	}
	pub := string(x.boss.must(200, "GET", "/me/plan", nil))
	if strings.Contains(pub, "Biz") {
		t.Fatalf("团队套餐不应作为升级建议: %s", pub)
	}
	// 套餐列表给成员
	eq(t, "可选团队套餐", len(x.boss.get("/team/plans")["data"].([]any)), 2)
}

// 功能与模型开关。
func TestTeamSwitches(t *testing.T) {
	x := newTeamT(t, 5)
	x.model()
	m := x.join("m@t.test", roleMember)
	x.boss.must(204, "PATCH", "/console/org", map[string]any{"settings": map[string]any{"disabledModels": []string{"demo"}, "disabledFeatures": []string{"webSearch"}}})
	chat := jsonOf[idOnly](m.must(201, "POST", "/chats", map[string]string{"model": "demo"})).ID
	if c, b := x.call("POST", api5+"/chats/"+chat+"/messages", m.tok, map[string]string{"text": "x", "model": "demo"}); c != 403 {
		t.Fatalf("关闭的模型应 403: %d %s", c, b)
	}
	eq(t, "功能开关", at(m.get("/me/plan"), "features.webSearch"), false)
	x.boss.must(204, "PATCH", "/console/org", map[string]any{"settings": map[string]any{"disabledModels": []string{}, "disabledFeatures": []string{}}})
	m.must(200, "POST", "/chats/"+chat+"/messages", map[string]string{"text": "x", "model": "demo"})
}

// 引导步骤：跳过与完成。
func TestTeamSetupSteps(t *testing.T) {
	x := newTeamT(t, 5)
	x.boss.must(204, "PATCH", "/team/setup", map[string]any{"skipped": []string{"invite", "nope"}})
	x.boss.must(204, "PATCH", "/console/org", map[string]any{"settings": map[string]any{"systemPrompt": "简洁"}})
	got := map[string]string{}
	for _, s := range at(x.boss.get("/team/home"), "setup.steps").([]any) {
		m := s.(map[string]any)
		got[m["id"].(string)] = fmt.Sprint(m["done"], m["skipped"])
	}
	b, _ := json.Marshal(got)
	eq(t, "步骤", string(b), `{"instructions":"true false","invite":"false true","knowledge":"false false","plan":"true false"}`)
}

// 连接池只有一条连接时，团队的读写都要能完成（事务里不能再要第二条连接）。
func TestTeamOneConn(t *testing.T) {
	x := newTeamT(t, 5)
	pid := x.teamPlan(t, "")
	u := x.user("amy@t.test", "")
	tok := x.link(0, roleMember)
	code := jsonOf[struct{ Codes []string }](x.root.must(201, "POST", "/platform/redeem-batches", map[string]any{"name": "t", "type": "team_plan", "planId": pid, "planDays": 30, "seats": 5, "count": 1})).Codes[0]
	cfg, err := pgxpool.ParseConfig(os.Getenv("LUNARIS_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	old := x.s.DB
	x.s.DB = p
	defer func() { x.s.DB = old; p.Close() }()
	for _, c := range []struct {
		u            *teamUser
		method, path string
		body         any
	}{{x.boss, "GET", "/team/home", nil}, {x.boss, "GET", "/team/billing", nil}, {x.boss, "GET", "/team/usage", nil}, {x.boss, "GET", "/team/assistants", nil}, {x.boss, "GET", "/team/plans", nil}, {x.boss, "GET", "/team/orders", nil}, {x.boss, "GET", "/orgs", nil}, {x.boss, "GET", "/me/plan", nil},
		{x.boss, "PATCH", "/team/billing", map[string]any{"quotaMode": "shared"}}, {x.boss, "POST", "/team/quote", map[string]any{"planId": pid, "action": "renew", "seats": 5}},
		{x.boss, "POST", "/redeem", map[string]any{"code": code, "orgId": x.org}}, {x.boss, "POST", "/console/members", map[string]any{"email": "q@t.test"}},
		{u, "POST", "/invitations/preview", map[string]any{"token": tok}}, {u, "POST", "/invitations/accept", map[string]any{"token": tok}}, {u, "POST", "/orgs", map[string]any{"name": "N"}},
		{x.root, "GET", "/platform/orgs", nil}, {x.root, "GET", "/platform/orgs/" + x.org, nil}, {x.root, "POST", "/platform/orgs/" + x.org + "/team-plan", map[string]any{"seats": 5, "days": 3}},
		{x.root, "PATCH", "/platform/orgs/" + x.org + "/seats", map[string]any{"seats": 9}}, {x.root, "POST", "/platform/orgs/" + x.org + "/credits", map[string]any{"amountDelta": 1}},
		{nil, "POST", "/auth/register", map[string]string{"email": "one@t.test", "password": "password1", "inviteToken": tok}}} {
		x.s.invalidateBilling()
		var body *strings.Reader = strings.NewReader("")
		if c.body != nil {
			b, _ := json.Marshal(c.body)
			body = strings.NewReader(string(b))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		req, _ := http.NewRequestWithContext(ctx, c.method, x.srv.URL+api5+c.path, body)
		if c.u != nil {
			req.Header.Set("Authorization", "Bearer "+c.u.tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("卡住：%s %s", c.method, c.path)
		} else {
			if resp.StatusCode >= 400 {
				t.Errorf("%s %s: %d", c.method, c.path, resp.StatusCode)
			}
			resp.Body.Close()
		}
		cancel()
	}
}
