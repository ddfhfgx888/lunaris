package httpapi

import (
	"strings"
	"testing"
)

// ---------- 单元测试 ----------

func TestApplyGroup(t *testing.T) {
	rnd := func() float64 { return 0 }
	cands := []routeCand{
		{RouteID: "a", ChannelID: "A", Priority: 10, Weight: 1},
		{RouteID: "b", ChannelID: "B", Priority: 1, Weight: 1},
		{RouteID: "c", ChannelID: "C", Priority: 5, Weight: 1},
	}
	ids := func(in []routeCand) string {
		var s []string
		for _, c := range in {
			s = append(s, c.RouteID)
		}
		return strings.Join(s, ",")
	}
	one := func(n int) *int { return &n }
	if got := ids(applyGroup(cands, nil, nil, rnd)); got != "a,c,b" {
		t.Fatalf("不分组按路由自身优先级: %s", got)
	}
	// 组内用覆盖值排序，组外（回退）排在最后
	g := &groupHit{FallbackToAll: true, Members: map[string]groupMember{
		"B": {Priority: one(9), Enabled: true}, "C": {Enabled: true},
	}}
	if got := ids(applyGroup(cands, g, nil, rnd)); got != "b,c,a" {
		t.Fatalf("组内 b(9) c(5)，组外 a 最后: %s", got)
	}
	g.FallbackToAll = false
	if got := ids(applyGroup(cands, g, nil, rnd)); got != "b,c" {
		t.Fatalf("不回退时只有组内: %s", got)
	}
	// 成员被停用 = 不在组内
	g.Members["B"] = groupMember{Priority: one(9), Enabled: false}
	if got := ids(applyGroup(cands, g, nil, rnd)); got != "c" {
		t.Fatalf("停用的成员不参与: %s", got)
	}
	// 组内没有候选：回退开启走全部，关闭则为空
	empty := &groupHit{FallbackToAll: false, Members: map[string]groupMember{"X": {Enabled: true}}}
	if got := applyGroup(cands, empty, nil, rnd); len(got) != 0 {
		t.Fatalf("不回退且组内为空应返回空: %v", got)
	}
	empty.FallbackToAll = true
	if got := ids(applyGroup(cands, empty, nil, rnd)); got != "a,c,b" {
		t.Fatalf("回退应走全部: %s", got)
	}
}

// ---------- 集成测试 ----------

func (e *rEnv) mkGroup(t *testing.T, body map[string]any) string {
	t.Helper()
	code, b := e.call("POST", api5+"/platform/route-groups", e.tok, body)
	if code != 201 {
		t.Fatalf("创建分组: %d %s", code, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (e *rEnv) putMembers(t *testing.T, gid string, members ...map[string]any) {
	t.Helper()
	if members == nil {
		members = []map[string]any{}
	}
	if code, b := e.call("PUT", api5+"/platform/route-groups/"+gid+"/members", e.tok, members); code != 200 {
		t.Fatalf("成员: %d %s", code, b)
	}
}

func (e *rEnv) putBindings(t *testing.T, gid string, bindings ...map[string]any) (int, []byte) {
	t.Helper()
	if bindings == nil {
		bindings = []map[string]any{}
	}
	return e.call("PUT", api5+"/platform/route-groups/"+gid+"/bindings", e.tok, bindings)
}

func (e *rEnv) sendAs(tok, slug string) (int, string) {
	chat := newChat5(e.env, tok)
	code, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, map[string]any{"text": "hi", "model": slug})
	return code, string(b)
}

type resolveT struct {
	Group *struct {
		ID, Name, Reason string
		FallbackToAll    bool
	}
	FallbackUsed bool
	Plan         *struct{ ID, Name string }
	Candidates   []struct {
		ChannelID, ChannelName string
		Priority, Weight       int
		InGroup                bool
	}
}

func (e *rEnv) resolve(t *testing.T, uid, model string) resolveT {
	t.Helper()
	code, b := e.call("GET", api5+"/platform/route-groups/resolve?userId="+uid+"&model="+model, e.tok, nil)
	if code != 200 {
		t.Fatalf("resolve: %d %s", code, b)
	}
	return jsonOf[resolveT](b)
}

func (e *rEnv) userID(t *testing.T, email string) string {
	var id string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// 同一个模型两个渠道；渠道 A 优先级更高。
type groupFixture struct {
	*rEnv
	upA, upB     *fakeUp
	chA, chB     string
	admin, bob   string // 用户 id
	bobTok       string
	org, planPro string
}

func newGroupFixture(t *testing.T) *groupFixture {
	e := newREnv(t)
	f := &groupFixture{rEnv: e, upA: okUp(t, "from-A"), upB: okUp(t, "from-B")}
	f.chA, f.chB = e.channel(t, "chan-A", f.upA.srv.URL), e.channel(t, "chan-B", f.upB.srv.URL)
	mid := e.model(t, "gm", f.chA, nil)
	e.routes(t, mid,
		map[string]any{"channelId": f.chA, "upstreamName": "ua", "priority": 10},
		map[string]any{"channelId": f.chB, "upstreamName": "ub", "priority": 1})
	f.bobTok = extUser(t, e.env, e.tok, "bob@x.com")
	f.admin, f.bob = e.userID(t, "a@x.com"), e.userID(t, "bob@x.com")
	_ = e.s.DB.QueryRow(t.Context(), `SELECT org_id::text FROM org_members WHERE user_id=$1`, f.bob).Scan(&f.org)
	f.planPro = e.mkPlan(t, map[string]any{"name": "Pro"})
	return f
}

func (e *rEnv) userOrgID(t *testing.T) string {
	_, org := e.userOrg(t)
	return org
}

func (f *groupFixture) hits() (a, b int32) { return f.upA.hits.Load(), f.upB.hits.Load() }

func (f *groupFixture) reset() {
	f.upA.hits.Store(0)
	f.upB.hits.Store(0)
}

func (f *groupFixture) expect(t *testing.T, tok, what string, wantA, wantB int32) {
	t.Helper()
	f.reset()
	if code, b := f.sendAs(tok, "gm"); code != 200 {
		t.Fatalf("%s: %d %s", what, code, b)
	}
	if a, b := f.hits(); a != wantA || b != wantB {
		t.Fatalf("%s: 渠道 A 命中 %d、B 命中 %d，期望 %d、%d", what, a, b, wantA, wantB)
	}
}

func TestRouteGroupRoutesUsersToDifferentChannels(t *testing.T) {
	f := newGroupFixture(t)
	gA := f.mkGroup(t, map[string]any{"name": "走A"})
	gB := f.mkGroup(t, map[string]any{"name": "走B"})
	f.putMembers(t, gA, map[string]any{"channelId": f.chA})
	f.putMembers(t, gB, map[string]any{"channelId": f.chB})

	// 没有任何绑定：按渠道自身优先级走 A
	f.expect(t, f.tok, "无分组-管理员", 1, 0)
	f.expect(t, f.bobTok, "无分组-bob", 1, 0)

	// 两个用户绑定不同的组 → 同一个模型实际走不同渠道（B 的优先级更低，不绑定就不会走到）
	if code, b := f.putBindings(t, gA, map[string]any{"type": "user", "id": f.admin}); code != 200 {
		t.Fatalf("绑定 A: %d %s", code, b)
	}
	if code, b := f.putBindings(t, gB, map[string]any{"type": "user", "id": f.bob}); code != 200 {
		t.Fatalf("绑定 B: %d %s", code, b)
	}
	f.expect(t, f.tok, "管理员绑定 A 组", 1, 0)
	f.expect(t, f.bobTok, "bob 绑定 B 组", 0, 1)

	// 调试接口：命中的组、原因、候选顺序（组内在前，组外为回退）
	r := f.resolve(t, f.bob, "gm")
	if r.Group == nil || r.Group.Name != "走B" || r.Group.Reason != "user" || r.FallbackUsed {
		t.Fatalf("resolve 命中不对: %+v", r.Group)
	}
	if len(r.Candidates) != 2 || r.Candidates[0].ChannelName != "chan-B" || !r.Candidates[0].InGroup || r.Candidates[1].ChannelName != "chan-A" || r.Candidates[1].InGroup {
		t.Fatalf("候选顺序应是组内 B 在前、组外 A 在后: %+v", r.Candidates)
	}
	if code, _ := f.call("GET", api5+"/platform/route-groups/resolve?userId="+f.bob, f.tok, nil); code != 400 {
		t.Fatalf("缺 model 应 400: %d", code)
	}
	if code, _ := f.call("GET", api5+"/platform/route-groups/resolve?userId=00000000-0000-0000-0000-000000000000&model=gm", f.tok, nil); code != 404 {
		t.Fatalf("用户不存在应 404: %d", code)
	}
	if code, _ := f.call("GET", api5+"/platform/route-groups/resolve?userId="+f.bob+"&model=nope", f.tok, nil); code != 404 {
		t.Fatalf("模型不存在应 404: %d", code)
	}
	if code, _ := f.call("GET", api5+"/platform/route-groups/resolve?userId="+f.bob+"&model=gm", f.bobTok, nil); code != 403 {
		t.Fatalf("普通用户不能用调试接口: %d", code)
	}

	// /v1 开放 API 同样走分组
	_, kb := f.call("POST", api5+"/api-keys", f.bobTok, map[string]any{"name": "k"})
	key := jsonOf[struct{ Key string }](kb).Key
	f.reset()
	if code, b := f.call("POST", "/v1/chat/completions", key, map[string]any{"model": "gm", "stream": false, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); code != 200 {
		t.Fatalf("/v1: %d %s", code, b)
	}
	if a, b := f.hits(); a != 0 || b != 1 {
		t.Fatalf("/v1 应走 bob 的 B 组: A=%d B=%d", a, b)
	}
}

func TestRouteGroupResolutionOrder(t *testing.T) {
	f := newGroupFixture(t)
	gUser := f.mkGroup(t, map[string]any{"name": "user组"})
	gOrg := f.mkGroup(t, map[string]any{"name": "org组"})
	gPlan := f.mkGroup(t, map[string]any{"name": "plan组"})
	gDef := f.mkGroup(t, map[string]any{"name": "默认组", "isDefault": true})
	// 每个组只含一个渠道：user→B，org→A，plan→B，默认→A；A 本来优先级就高，所以靠“reason”和命中数共同判断
	f.putMembers(t, gUser, map[string]any{"channelId": f.chB})
	f.putMembers(t, gOrg, map[string]any{"channelId": f.chA})
	f.putMembers(t, gPlan, map[string]any{"channelId": f.chB})
	f.putMembers(t, gDef, map[string]any{"channelId": f.chA})

	reason := func() string {
		r := f.resolve(t, f.bob, "gm")
		if r.Group == nil {
			return "none"
		}
		return r.Group.Reason
	}
	// 只有默认组
	if got := reason(); got != "default" {
		t.Fatalf("应命中默认组: %s", got)
	}
	f.expect(t, f.bobTok, "默认组", 1, 0)

	// 套餐绑定 > 默认组
	f.subscribe(t, f.bob, f.planPro)
	f.putBindings(t, gPlan, map[string]any{"type": "plan", "id": f.planPro})
	if got := reason(); got != "plan" {
		t.Fatalf("套餐绑定应优先于默认组: %s", got)
	}
	f.expect(t, f.bobTok, "套餐组", 0, 1)
	if r := f.resolve(t, f.bob, "gm"); r.Plan == nil || r.Plan.Name != "Pro" {
		t.Fatalf("resolve 应带套餐: %+v", r.Plan)
	}

	// 组织绑定 > 套餐绑定
	f.putBindings(t, gOrg, map[string]any{"type": "org", "id": f.org}, map[string]any{"type": "org", "id": f.userOrgID(t)})
	if got := reason(); got != "org" {
		t.Fatalf("组织绑定应优先于套餐: %s", got)
	}
	f.expect(t, f.bobTok, "组织组", 1, 0)

	// 用户绑定 > 组织绑定
	f.putBindings(t, gUser, map[string]any{"type": "user", "id": f.bob})
	if got := reason(); got != "user" {
		t.Fatalf("用户绑定应最优先: %s", got)
	}
	f.expect(t, f.bobTok, "用户组", 0, 1)
	// 管理员没有用户绑定、没有订阅：命中组织组
	if r := f.resolve(t, f.admin, "gm"); r.Group == nil || r.Group.Reason != "org" {
		t.Fatalf("管理员应命中组织绑定: %+v", r.Group)
	}

	// 停用的组视为不存在，顺位下移
	if code, b := f.call("PATCH", api5+"/platform/route-groups/"+gUser, f.tok, map[string]any{"enabled": false}); code != 200 {
		t.Fatalf("停用: %d %s", code, b)
	}
	if got := reason(); got != "org" {
		t.Fatalf("停用用户组后应落到组织组: %s", got)
	}

	// 删除组：其绑定一并删除，用户落回下一顺位；最后没有任何组 = 不分组
	var n int
	if code, _ := f.call("DELETE", api5+"/platform/route-groups/"+gOrg, f.tok, nil); code != 204 {
		t.Fatalf("删除组: %d", code)
	}
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_group_bindings WHERE group_id::text=$1`, gOrg).Scan(&n)
	if n != 0 {
		t.Fatalf("删除组应同时删除绑定: %d", n)
	}
	if got := reason(); got != "plan" {
		t.Fatalf("删除组织组后应落到套餐组: %s", got)
	}
	if code, _ := f.call("GET", api5+"/platform/route-groups/"+gOrg, f.tok, nil); code != 404 {
		t.Fatalf("已删除的组应 404: %d", code)
	}
	if code, _ := f.call("DELETE", api5+"/platform/route-groups/"+gOrg, f.tok, nil); code != 404 {
		t.Fatalf("重复删除应 404: %d", code)
	}
	f.call("DELETE", api5+"/platform/route-groups/"+gPlan, f.tok, nil)
	if got := reason(); got != "default" {
		t.Fatalf("应落到默认组: %s", got)
	}
	f.call("DELETE", api5+"/platform/route-groups/"+gDef, f.tok, nil)
	if got := reason(); got != "none" {
		t.Fatalf("没有任何组时应不分组: %s", got)
	}
	f.expect(t, f.bobTok, "不分组", 1, 0)
}

func TestRouteGroupOverridesAndFallback(t *testing.T) {
	f := newGroupFixture(t)
	g := f.mkGroup(t, map[string]any{"name": "g"})
	f.putBindings(t, g, map[string]any{"type": "user", "id": f.bob})

	// 覆盖优先级：B 在组内被提到比 A 高
	f.putMembers(t, g, map[string]any{"channelId": f.chA, "priority": 1}, map[string]any{"channelId": f.chB, "priority": 50})
	f.expect(t, f.bobTok, "组内优先级覆盖", 0, 1)
	if r := f.resolve(t, f.bob, "gm"); r.Candidates[0].ChannelName != "chan-B" || r.Candidates[0].Priority != 50 || r.Candidates[1].Priority != 1 {
		t.Fatalf("resolve 应显示覆盖后的优先级: %+v", r.Candidates)
	}
	// 缺省沿用路由自己的优先级（A=10 > B=1）
	f.putMembers(t, g, map[string]any{"channelId": f.chA}, map[string]any{"channelId": f.chB})
	f.expect(t, f.bobTok, "沿用路由优先级", 1, 0)
	// 成员 enabled=false：该渠道退出组，A 在组内、B 作为组外回退
	f.putMembers(t, g, map[string]any{"channelId": f.chB, "enabled": false}, map[string]any{"channelId": f.chA})
	if r := f.resolve(t, f.bob, "gm"); r.Candidates[0].ChannelName != "chan-A" || r.Candidates[1].InGroup {
		t.Fatalf("停用成员不应在组内: %+v", r.Candidates)
	}

	// 组内没有该模型的可用路由：第三个渠道没有挂这个模型
	chC := f.channel(t, "chan-C", okUp(t, "from-C").srv.URL)
	f.putMembers(t, g, map[string]any{"channelId": chC})
	f.expect(t, f.bobTok, "fallbackToAll=true 回退到全部路由", 1, 0)
	if r := f.resolve(t, f.bob, "gm"); !r.FallbackUsed || r.Group == nil || !r.Group.FallbackToAll {
		t.Fatalf("resolve 应标记使用了回退: %+v", r)
	}
	if code, b := f.call("PATCH", api5+"/platform/route-groups/"+g, f.tok, map[string]any{"fallbackToAll": false}); code != 200 {
		t.Fatalf("关闭回退: %d %s", code, b)
	}
	f.reset()
	code, b := f.sendAs(f.bobTok, "gm")
	if code != 400 || errCode([]byte(b)) != "model.unavailable" {
		t.Fatalf("fallbackToAll=false 且组内无路由应 400 model.unavailable: %d %s", code, b)
	}
	if a, bb := f.hits(); a+bb != 0 {
		t.Fatalf("不应请求任何上游: %d %d", a, bb)
	}
	// 没绑定的管理员不受影响
	f.expect(t, f.tok, "未绑定用户不受影响", 1, 0)
}

func TestRouteGroupFailoverStaysInGroup(t *testing.T) {
	e := newREnv(t)
	bad1, bad2, good, outside := errUp(t, 500), errUp(t, 500), okUp(t, "good"), okUp(t, "outside")
	cBad1, cBad2 := e.channel(t, "bad1", bad1.srv.URL), e.channel(t, "bad2", bad2.srv.URL)
	cGood, cOut := e.channel(t, "good", good.srv.URL), e.channel(t, "outside", outside.srv.URL)
	mid := e.model(t, "fm", cBad1, nil)
	e.routes(t, mid,
		map[string]any{"channelId": cBad1, "upstreamName": "x", "priority": 5},
		map[string]any{"channelId": cBad2, "upstreamName": "x", "priority": 5},
		map[string]any{"channelId": cGood, "upstreamName": "x", "priority": 1},
		map[string]any{"channelId": cOut, "upstreamName": "x", "priority": 100})
	g := e.mkGroup(t, map[string]any{"name": "组", "isDefault": true, "fallbackToAll": false})
	e.putMembers(t, g, map[string]any{"channelId": cBad1}, map[string]any{"channelId": cBad2}, map[string]any{"channelId": cGood})

	// 组内故障转移：两个坏渠道失败后切到组内的好渠道；组外优先级最高的渠道完全不会被碰
	if code, b := e.send("fm", nil); code != 200 {
		t.Fatalf("组内故障转移: %d %s", code, b)
	}
	if good.hits.Load() != 1 || outside.hits.Load() != 0 || bad1.hits.Load()+bad2.hits.Load() != 2 {
		t.Fatalf("应坏、坏、好依次尝试且不碰组外: bad1=%d bad2=%d good=%d out=%d", bad1.hits.Load(), bad2.hits.Load(), good.hits.Load(), outside.hits.Load())
	}

	// 组内全部失败：回退关闭时报错，组外渠道仍不被使用
	routeBreaker.reset()
	e.putMembers(t, g, map[string]any{"channelId": cBad1}, map[string]any{"channelId": cBad2})
	outside.hits.Store(0)
	if code, b := e.send("fm", nil); code == 200 && !strings.Contains(b, "event: error") {
		t.Fatalf("组内全失败且不回退应报错: %d %s", code, b)
	}
	if outside.hits.Load() != 0 {
		t.Fatalf("不回退时不应切到组外: %d", outside.hits.Load())
	}

	// 回退开启：组内失败后，最后才切到组外
	routeBreaker.reset()
	if code, b := e.call("PATCH", api5+"/platform/route-groups/"+g, e.tok, map[string]any{"fallbackToAll": true}); code != 200 {
		t.Fatalf("开启回退: %d %s", code, b)
	}
	bad1.hits.Store(0)
	bad2.hits.Store(0)
	outside.hits.Store(0)
	if code, b := e.send("fm", nil); code != 200 {
		t.Fatalf("回退开启时应在组内失败后切到组外: %d %s", code, b)
	}
	// 最多尝试 3 条：组内两个坏渠道在前，第三条才是组外
	if bad1.hits.Load() != 1 || bad2.hits.Load() != 1 || outside.hits.Load() != 1 {
		t.Fatalf("顺序应为组内 bad1/bad2 再组外: bad1=%d bad2=%d out=%d", bad1.hits.Load(), bad2.hits.Load(), outside.hits.Load())
	}
}

// ---------- 管理接口 ----------

func TestRouteGroupAdminAPI(t *testing.T) {
	f := newGroupFixture(t)
	type detail struct {
		ID, Name, Description string
		Enabled, IsDefault    bool
		FallbackToAll         bool
		MemberCount           int
		BindingCount          int
		Members               []struct {
			ChannelID, ChannelName string
			Priority, Weight       *int
			Enabled                bool
		}
		Bindings []struct{ Type, ID, Label string }
	}
	code, b := f.call("POST", api5+"/platform/route-groups", f.tok, map[string]any{"name": "G1", "description": "d"})
	if code != 201 {
		t.Fatalf("创建: %d %s", code, b)
	}
	g1 := jsonOf[detail](b)
	if !g1.Enabled || !g1.FallbackToAll || g1.IsDefault || g1.Description != "d" {
		t.Fatalf("缺省应启用、回退开启、非默认: %+v", g1)
	}
	if code, b = f.call("POST", api5+"/platform/route-groups", f.tok, map[string]any{"name": "G1"}); code != 409 || errCode(b) != "routegroup.name_taken" {
		t.Fatalf("同名应 409: %d %s", code, b)
	}
	if code, b = f.call("POST", api5+"/platform/route-groups", f.tok, map[string]any{"name": " "}); code != 400 {
		t.Fatalf("空名称应 400: %d %s", code, b)
	}
	if code, _ = f.call("POST", api5+"/platform/route-groups", f.bobTok, map[string]any{"name": "x"}); code != 403 {
		t.Fatalf("普通用户应 403: %d", code)
	}

	// 默认组最多一个
	g2 := f.mkGroup(t, map[string]any{"name": "G2", "isDefault": true})
	f.call("PATCH", api5+"/platform/route-groups/"+g1.ID, f.tok, map[string]any{"isDefault": true})
	var nDef int
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_groups WHERE is_default`).Scan(&nDef)
	if nDef != 1 {
		t.Fatalf("默认组应恰好 1 个: %d", nDef)
	}
	var defName string
	_ = f.s.DB.QueryRow(t.Context(), `SELECT name FROM route_groups WHERE is_default`).Scan(&defName)
	if defName != "G1" {
		t.Fatalf("后设置的应成为默认: %s", defName)
	}
	if code, b = f.call("PATCH", api5+"/platform/route-groups/"+g2, f.tok, map[string]any{"name": "G1"}); code != 409 {
		t.Fatalf("改成已有名称应 409: %d %s", code, b)
	}

	// 成员：整体替换；校验
	f.putMembers(t, g1.ID, map[string]any{"channelId": f.chA, "priority": 3, "weight": 7}, map[string]any{"channelId": f.chB, "enabled": false})
	for name, body := range map[string][]map[string]any{
		"渠道不存在": {{"channelId": "00000000-0000-0000-0000-000000000000"}},
		"渠道重复":  {{"channelId": f.chA}, {"channelId": f.chA}},
		"权重为 0": {{"channelId": f.chA, "weight": 0}},
	} {
		if c, bb := f.call("PUT", api5+"/platform/route-groups/"+g1.ID+"/members", f.tok, body); c != 400 || errCode(bb) != "routegroup.invalid" {
			t.Fatalf("%s 应 400: %d %s", name, c, bb)
		}
	}
	// 也接受 {"members":[...]} 的包装形式
	if c, bb := f.call("PUT", api5+"/platform/route-groups/"+g1.ID+"/members", f.tok, map[string]any{"members": []map[string]any{{"channelId": f.chA, "priority": 3, "weight": 7}, {"channelId": f.chB, "enabled": false}}}); c != 200 {
		t.Fatalf("包装形式: %d %s", c, bb)
	}

	// 绑定：同一对象只能在一个组；冲突时说明在哪个组
	if c, bb := f.putBindings(t, g1.ID, map[string]any{"type": "user", "id": f.bob}, map[string]any{"type": "org", "id": f.org}, map[string]any{"type": "plan", "id": f.planPro}); c != 200 {
		t.Fatalf("绑定: %d %s", c, bb)
	}
	c, bb := f.putBindings(t, g2, map[string]any{"type": "user", "id": f.bob})
	if c != 409 || errCode(bb) != "routegroup.conflict" || !strings.Contains(string(bb), "G1") || !strings.Contains(string(bb), "bob@x.com") {
		t.Fatalf("冲突应 409 并说明在哪个组: %d %s", c, bb)
	}
	// 冲突没有改动任何数据
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_group_bindings WHERE group_id::text=$1`, g2).Scan(&nDef)
	if nDef != 0 {
		t.Fatalf("冲突时不应写入: %d", nDef)
	}
	// 整体替换同一个组自己的绑定不算冲突
	if c, bb := f.putBindings(t, g1.ID, map[string]any{"type": "user", "id": f.bob}, map[string]any{"type": "org", "id": f.org}, map[string]any{"type": "plan", "id": f.planPro}); c != 200 {
		t.Fatalf("重复提交自己的绑定: %d %s", c, bb)
	}
	for name, body := range map[string][]map[string]any{
		"类型无效":  {{"type": "team", "id": f.bob}},
		"用户不存在": {{"type": "user", "id": "00000000-0000-0000-0000-000000000000"}},
		"重复":    {{"type": "user", "id": f.admin}, {"type": "user", "id": f.admin}},
	} {
		if c, bb := f.putBindings(t, g2, body...); c != 400 || errCode(bb) != "routegroup.invalid" {
			t.Fatalf("%s 应 400: %d %s", name, c, bb)
		}
	}

	// 详情带成员和绑定的显示名
	code, b = f.call("GET", api5+"/platform/route-groups/"+g1.ID, f.tok, nil)
	d := jsonOf[detail](b)
	if code != 200 || len(d.Members) != 2 || len(d.Bindings) != 3 {
		t.Fatalf("详情: %d %s", code, b)
	}
	labels := map[string]string{}
	for _, x := range d.Bindings {
		labels[x.Type] = x.Label
	}
	if labels["user"] != "bob@x.com" || labels["plan"] != "Pro" || labels["org"] == "" {
		t.Fatalf("绑定应带邮箱 / 组织名 / 套餐名: %+v", labels)
	}
	var chanA struct {
		Priority, Weight *int
		ChannelName      string
	}
	for _, m := range d.Members {
		if m.ChannelID == f.chA {
			chanA.Priority, chanA.Weight, chanA.ChannelName = m.Priority, m.Weight, m.ChannelName
		}
	}
	if chanA.ChannelName != "chan-A" || chanA.Priority == nil || *chanA.Priority != 3 || chanA.Weight == nil || *chanA.Weight != 7 {
		t.Fatalf("成员应带渠道名与覆盖值: %+v", chanA)
	}

	// 列表带数量
	lst := jsonOf[struct{ Data []detail }](mustBody(f.call("GET", api5+"/platform/route-groups", f.tok, nil))).Data
	if len(lst) != 2 {
		t.Fatalf("列表: %+v", lst)
	}
	for _, x := range lst {
		if x.ID == g1.ID && (x.MemberCount != 2 || x.BindingCount != 3) {
			t.Fatalf("数量不对: %+v", x)
		}
	}

	// 删除套餐会清掉它的分组绑定；套餐被订阅时不能删
	other := f.mkPlan(t, map[string]any{"name": "Other"})
	f.putBindings(t, g2, map[string]any{"type": "plan", "id": other})
	if c, _ := f.call("DELETE", api5+"/platform/plans/"+other, f.tok, nil); c != 204 {
		t.Fatalf("删除套餐: %d", c)
	}
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_group_bindings WHERE subject_id::text=$1`, other).Scan(&nDef)
	if nDef != 0 {
		t.Fatalf("删除套餐应清理其绑定: %d", nDef)
	}
	// 删除渠道会从组成员里消失
	f.call("DELETE", api5+"/platform/channels/"+f.chB, f.tok, nil)
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_group_members WHERE channel_id::text=$1`, f.chB).Scan(&nDef)
	if nDef != 0 {
		t.Fatalf("删除渠道应移除成员: %d", nDef)
	}
	// 审计
	var audits int
	_ = f.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_logs WHERE action LIKE 'routegroup.%'`).Scan(&audits)
	if audits < 5 {
		t.Fatalf("应记录审计日志: %d", audits)
	}
}
