package httpapi

import "testing"

// 团队购买记录：只给能管理账单的人；付款入口只给下单人；需要核对的订单有标记。
func TestTeamOrderHistory(t *testing.T) {
	x := newTeamPay(t, "orders@x.com")
	first := x.mk("new", 3)
	x.pay(1, first)
	x.mk("renew", 4)
	enter := func(u *teamUser) {
		c, b := x.call("POST", api5+"/auth/login", "", map[string]string{"email": u.email, "password": "password1"})
		if c != 200 {
			t.Fatalf("登录 %s: %d %s", u.email, c, b)
		}
		tp := jsonOf[tokenPair](b)
		u.tok, u.refresh = tp.AccessToken, tp.RefreshToken
		u.switchOrg(x.org)
	}
	enter(x.boss)
	list := func(u *teamUser) []any { return u.get("/team/orders")["data"].([]any) }
	got := list(x.boss)
	eq(t, "条数", len(got), 2)
	a, b := got[0].(map[string]any), got[1].(map[string]any)
	eq(t, "最新在前", a["action"], "renew")
	eq(t, "自己的", a["mine"], true)
	eq(t, "待支付有付款码", a["qrcode"] != "", true)
	eq(t, "已支付", b["status"], "paid")
	eq(t, "不需核对", b["underReview"], false)
	eq(t, "不含用户编号", b["userId"], nil)

	x.sql(t, `UPDATE payment_orders SET review_reason='金额不符' WHERE id=$1::uuid`, a["id"])
	held := list(x.boss)[0].(map[string]any)
	eq(t, "核对中", held["underReview"], true)
	eq(t, "核对中不给付款码", held["qrcode"], nil)
	eq(t, "不透露原因", held["reviewReason"], nil)

	// 另一位所有者看得到记录，但没有付款入口；普通成员看不到
	tok, uid := x.user(t, "second@x.com")
	x.sql(t, `INSERT INTO org_members (org_id, user_id, role_id, status) SELECT $1::uuid, $2::uuid, id, 'active' FROM roles WHERE org_id IS NULL AND name='所有者'`, x.org, uid)
	u := &teamUser{t: t, e: x.env, email: "second@x.com", tok: tok}
	enter(u)
	o := list(u)[0].(map[string]any)
	eq(t, "不是自己的", o["mine"], false)
	eq(t, "没有付款入口", o["qrcode"], nil)
	x.sql(t, `UPDATE org_members SET role_id=(SELECT id FROM roles WHERE org_id IS NULL AND name='成员') WHERE org_id=$1::uuid AND user_id=$2::uuid`, x.org, uid)
	u.want(403, "auth.forbidden", "GET", "/team/orders", nil)
}
