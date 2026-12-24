package httpapi

import (
	"context"
	"sync"
	"testing"
	"time"
)

// 多个请求在窗口用满后同时结算；返回扣到的与没收到的合计。
func (x *teamT) settleMany(t *testing.T, org, uid string, n int, cost int64) (charged, missed, total int) {
	t.Helper()
	before := x.num(t, `SELECT COALESCE(max(id),0)::int FROM usage_records`)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x.s.settle(context.Background(), org, uid, "", "demo", usageCounts{In: 1, Out: 1}, cost, time.Millisecond, "done")
		}()
	}
	wg.Wait()
	sum := func(col string) int { return x.num(t, `SELECT COALESCE(sum(`+col+`),0)::int FROM usage_records WHERE id>$1`, before) }
	eq(t, "每次都有记录", x.num(t, `SELECT count(*) FROM usage_records WHERE id>$1`, before), n)
	return sum("charged_micro"), sum("uncollected_micro"), sum("cost_micro")
}

// 个人空间：关掉额外用量后不动余额；开启后并行请求最多扣到 0，差额有记录。
func TestChargeFloorPersonal(t *testing.T) {
	x := newTeamT(t, 2)
	ctx := t.Context()
	u := x.user("floor@t.test", "")
	uid := u.id()
	var org string
	if err := x.s.DB.QueryRow(ctx, `SELECT m.org_id::text FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=$1 AND o.type='personal'`, uid).Scan(&org); err != nil {
		t.Fatal(err)
	}
	x.sql(t, `INSERT INTO plans (name, is_default) SELECT '默认', true WHERE NOT EXISTS (SELECT 1 FROM plans WHERE is_default)`)
	x.sql(t, `UPDATE plans SET limit_5h_micro=1000000, limit_7d_micro=0 WHERE is_default`)
	bal := func() int { return x.num(t, `SELECT COALESCE(sum(balance_micro),0)::int FROM credit_accounts WHERE user_id=$1`, uid) }
	x.sql(t, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 1500000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=1500000`, uid)
	x.usage(uid, org, 1000000, false) // 窗口已满

	c, m, n := x.settleMany(t, org, uid, 4, 700000)
	eq(t, "关闭时不扣", c, 0)
	eq(t, "按套餐用量记，不算未收到", m, 0)
	eq(t, "用量仍计入", n, 2800000)
	eq(t, "余额不变", bal(), 1500000)
	eq(t, "没有流水", x.num(t, `SELECT count(*) FROM credit_ledger WHERE user_id=$1 AND reason='usage'`, uid), 0)

	u.must(204, "PUT", "/me/preferences", map[string]any{"allowExtraUsage": true})
	c, m, _ = x.settleMany(t, org, uid, 4, 700000)
	eq(t, "扣到 0 为止", c, 1500000)
	eq(t, "差额有记录", m, 1300000)
	eq(t, "余额为 0", bal(), 0)
	eq(t, "流水从不为负", x.num(t, `SELECT count(*) FROM credit_ledger WHERE user_id=$1 AND balance_after_micro<0`, uid), 0)
	eq(t, "流水合计等于扣到的", x.num(t, `SELECT -sum(delta_micro)::int FROM credit_ledger WHERE user_id=$1 AND reason='usage'`, uid), 1500000)

	// 补正：实际花费更高时，余额不够的部分同样记为未收到；更低时退还多扣的
	rec := x.num(t, `SELECT id::int FROM usage_records WHERE user_id=$1 AND charged_micro=700000 ORDER BY id LIMIT 1`, uid)
	cfg := x.s.billingCfg(ctx)
	cfg.CostBasis = costBasisUpstream
	x.sql(t, `UPDATE credit_accounts SET balance_micro=100000 WHERE user_id=$1`, uid)
	if ok, _, _, trued, err := x.s.applyCostMatch(ctx, cfg, costMatch{RecID: int64(rec), Kind: "exact"}, 1000000, 1); err != nil || !ok || !trued {
		t.Fatalf("补正: %v %v %v", ok, trued, err)
	}
	eq(t, "补收到 0 为止", x.num(t, `SELECT charged_micro::int FROM usage_records WHERE id=$1`, rec), 800000)
	eq(t, "补收差额", x.num(t, `SELECT uncollected_micro::int FROM usage_records WHERE id=$1`, rec), 200000)
	eq(t, "补正后余额", bal(), 0)
	x.sql(t, `UPDATE usage_records SET upstream_cost_micro=NULL WHERE id=$1`, rec)
	if ok, _, _, _, err := x.s.applyCostMatch(ctx, cfg, costMatch{RecID: int64(rec), Kind: "exact"}, 500000, 1); err != nil || !ok {
		t.Fatalf("退还: %v %v", ok, err)
	}
	eq(t, "退还多扣的", bal(), 300000)
	eq(t, "不再有差额", x.num(t, `SELECT uncollected_micro::int FROM usage_records WHERE id=$1`, rec), 0)
}

// 团队空间：额外用量关闭时不动团队额度；开启后并行请求不超过成员月上限，也不会扣成负数；个人积分始终不动。
func TestChargeFloorTeam(t *testing.T) {
	x := newTeamT(t, 3)
	x.teamPlan(t, `limit_5h_micro=1000000, limit_7d_micro=0`)
	uid := x.join("m@t.test", roleMember).id()
	x.sql(t, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 9000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=9000000`, uid)
	x.sql(t, `INSERT INTO org_credit_accounts (org_id, balance_micro) VALUES ($1, 2000000) ON CONFLICT (org_id) DO UPDATE SET balance_micro=2000000`, x.org)
	x.usage(uid, x.org, 1000000, true)
	team := func() int { return x.num(t, `SELECT balance_micro::int FROM org_credit_accounts WHERE org_id=$1`, x.org) }

	c, m, n := x.settleMany(t, x.org, uid, 4, 700000)
	eq(t, "关闭时不扣", c, 0)
	eq(t, "关闭时不算未收到", m, 0)
	eq(t, "用量仍计入", n, 2800000)
	eq(t, "团队额度不变", team(), 2000000)

	x.boss.must(200, "PATCH", "/team/billing", map[string]any{"extraEnabled": true, "defaultMemberCapAmount": 1})
	c, m, _ = x.settleMany(t, x.org, uid, 4, 700000)
	eq(t, "不超过成员月上限", c, 1000000)
	eq(t, "超出上限的有记录", m, 1800000)
	eq(t, "团队额度剩余", team(), 1000000)

	x.boss.must(204, "PATCH", "/team/members/"+uid+"/cap", map[string]any{"capAmount": 100})
	c, m, _ = x.settleMany(t, x.org, uid, 4, 700000)
	eq(t, "扣到 0 为止", c, 1000000)
	eq(t, "差额有记录", m, 1800000)
	eq(t, "团队额度为 0", team(), 0)
	eq(t, "个人积分不动", x.num(t, `SELECT balance_micro::int FROM credit_accounts WHERE user_id=$1`, uid), 9000000)
}
