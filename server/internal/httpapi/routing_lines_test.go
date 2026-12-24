package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

var msgStartRe = regexp.MustCompile(`event: message.start\ndata: (\{.*\})`)

func TestValidateLineSelect(t *testing.T) {
	if b, msg := validateLineSelect(json.RawMessage(`{"enabled":false}`)); msg != "" || string(b) != `{"enabled":false}` {
		t.Fatalf("%s %s", b, msg)
	}
	for _, bad := range []string{`{}`, `{"enabled":"x"}`, `{"enabled":true,"x":1}`, `true`} {
		if _, msg := validateLineSelect(json.RawMessage(bad)); msg == "" {
			t.Fatalf("应拒绝 %s", bad)
		}
	}
}

func TestRouteLines(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	fast := okUp(t, "from-fast")
	eco := okUp(t, "from-eco")
	other := okUp(t, "from-other")
	chF := e.channel(t, "OpenRouterX", fast.srv.URL)
	chE := e.channel(t, "EconomyY", eco.srv.URL)
	chX := e.channel(t, "OtherZ", other.srv.URL)
	mid := e.model(t, "gpt-6.1", chF, nil)
	// 自动：日常对话走 fast（purposes=chat），长程走 eco（purposes=code，优先级更高）
	e.routes(t, mid,
		map[string]any{"channelId": chF, "upstreamName": "up-fast-secret", "purposes": []string{"chat", "auxiliary"}},
		map[string]any{"channelId": chE, "upstreamName": "up-eco-secret", "purposes": []string{"code"}, "priority": 100})
	e.model(t, "solo", chX, nil) // 只在 OtherZ 上，用于“线路里没有该模型”

	mkLine := func(body map[string]any, chans ...string) string {
		t.Helper()
		c, b := e.call("POST", api5+"/platform/route-groups", e.tok, body)
		if c != 201 {
			t.Fatalf("建线路：%d %s", c, b)
		}
		id := jsonOf[struct{ ID string }](b).ID
		var ms []map[string]any
		for _, ch := range chans {
			ms = append(ms, map[string]any{"channelId": ch})
		}
		if c, b := e.call("PUT", api5+"/platform/route-groups/"+id+"/members", e.tok, map[string]any{"members": ms}); c != 200 {
			t.Fatalf("成员：%d %s", c, b)
		}
		return id
	}
	gFast := mkLine(map[string]any{"name": "fast", "label": "快速", "description": "响应更快，适合日常对话", "userSelectable": true, "sortOrder": 1}, chF)
	gEco := mkLine(map[string]any{"name": "eco", "label": "经济", "description": "成本更低", "userSelectable": true, "sortOrder": 2}, chE)
	gSecret := mkLine(map[string]any{"name": "secret", "sortOrder": 3}, chE) // 不允许用户选择
	otherPlan := e.mkPlan(t, map[string]any{"name": "other-plan"})
	gPlan := mkLine(map[string]any{"name": "planonly", "label": "专享", "userSelectable": true, "sortOrder": 4, "planIds": []string{otherPlan}}, chF)
	gEmpty := mkLine(map[string]any{"name": "empty", "label": "空线路", "userSelectable": true}, chX) // gpt-6.1 在这条线路上没有路由

	// 路由组 CRUD 校验与回显
	if c, b := e.call("PATCH", api5+"/platform/route-groups/"+gFast, e.tok, map[string]any{"label": strings.Repeat("长", 41)}); c != 400 {
		t.Fatalf("label 过长应 400：%d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/platform/route-groups/"+gFast, e.tok, map[string]any{"planIds": []string{"x"}}); c != 400 {
		t.Fatalf("planIds 无效应 400：%d %s", c, b)
	}
	det := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/route-groups/"+gFast, e.tok, nil)))
	if det["label"] != "快速" || det["userSelectable"] != true || det["sortOrder"] != float64(1) || det["displayLabel"] != "快速" {
		t.Fatalf("回显：%v", det)
	}
	if d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/route-groups/"+gSecret, e.tok, nil))); d["displayLabel"] != "secret" || d["userSelectable"] != false {
		t.Fatalf("默认值：%v", d)
	}

	user := extUser(t, e.env, e.tok, "u@x.com")
	redeemAmount(t, e.env, e.tok, user, map[string]any{"amount": 50})
	me := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil)))
	var userOrg string
	_ = e.s.DB.QueryRow(ctx, `SELECT org_id::text FROM org_members WHERE user_id=$1 LIMIT 1`, me.ID).Scan(&userOrg)

	type lineT struct {
		ID, Label, Description string
		Available, IsDefault   bool
	}
	type modelT struct {
		ID          string
		Lines       []lineT
		DefaultLine *string
	}
	modelOf := func(tok, slug string) (modelT, string) {
		t.Helper()
		b := mustBody(e.call("GET", api5+"/models", tok, nil))
		for _, m := range jsonOf[struct{ Data []modelT }](b).Data {
			if m.ID == slug {
				return m, string(b)
			}
		}
		t.Fatalf("没有模型 %s：%s", slug, b)
		return modelT{}, ""
	}
	ids := func(ls []lineT) string {
		var out []string
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return strings.Join(out, ",")
	}
	send := func(tok string, extra map[string]any) (int, string) {
		t.Helper()
		chat := newChat5(e.env, tok)
		body := map[string]any{"text": "hi", "model": "gpt-6.1"}
		for k, v := range extra {
			body[k] = v
		}
		c, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, body)
		return c, string(b)
	}
	lastLine := func() *string {
		var g *string
		_ = e.s.DB.QueryRow(ctx, `SELECT route_group_id::text FROM usage_records WHERE user_id=$1 ORDER BY id DESC LIMIT 1`, me.ID).Scan(&g)
		return g
	}

	// 1) GET /models：普通用户只看到允许选择、套餐命中、且该模型在线路里有路由的线路；不暴露渠道 / 上游名
	m, raw := modelOf(user, "gpt-6.1")
	if ids(m.Lines) != gFast+","+gEco || m.DefaultLine == nil || *m.DefaultLine != "auto" || !m.Lines[0].Available || m.Lines[0].Label != "快速" || m.Lines[0].Description == "" {
		t.Fatalf("用户线路：%+v", m)
	}
	for _, leak := range []string{"OpenRouterX", "EconomyY", "up-fast-secret", "up-eco-secret"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("GET /models 泄露了 %s", leak)
		}
	}
	if s, _ := modelOf(user, "solo"); len(s.Lines) != 1 || s.Lines[0].ID != gEmpty {
		t.Fatalf("solo 线路：%+v", s)
	}
	// 管理员看到全部启用的线路（含不允许用户选择、套餐限定的）
	if am, _ := modelOf(e.tok, "gpt-6.1"); ids(am.Lines) != gFast+","+gEco+","+gSecret+","+gPlan {
		t.Fatalf("管理员线路：%+v", am)
	}

	// 2) 自动：日常对话走 fast；SSE 回显 line=auto
	c, b := send(user, nil)
	if c != 200 || !strings.Contains(b, "from-fast") || !strings.Contains(b, `"line":{"id":"auto","label":"自动","source":"auto"}`) {
		t.Fatalf("自动：%d %s", c, b)
	}
	if g := lastLine(); g != nil {
		t.Fatalf("自动时 route_group_id 应为空：%v", *g)
	}

	// 3) 显式线路：经济线路 → eco（用途分流本应选 fast，显式线路不受用途重排影响）
	ecoBefore := eco.hits.Load()
	c, b = send(user, map[string]any{"routeGroupId": gEco})
	if c != 200 || !strings.Contains(b, "from-eco") || eco.hits.Load() != ecoBefore+1 {
		t.Fatalf("显式经济：%d %s", c, b)
	}
	start := msgStartRe.FindStringSubmatch(b)
	if start == nil || !strings.Contains(start[1], `"id":"`+gEco+`"`) || !strings.Contains(start[1], `"label":"经济"`) || !strings.Contains(start[1], `"source":"explicit"`) {
		t.Fatalf("message.start 线路：%s", b)
	}
	// 普通用户的响应里不出现渠道名、上游模型名
	for _, leak := range []string{"OpenRouterX", "EconomyY", "up-eco-secret", `"channel"`} {
		if strings.Contains(b, leak) {
			t.Fatalf("普通用户 SSE 泄露了 %s：%s", leak, b)
		}
	}
	if g := lastLine(); g == nil || *g != gEco {
		t.Fatalf("用量记录 route_group_id：%v", g)
	}
	// 别名 line
	if c, b := send(user, map[string]any{"line": gEco}); c != 200 || !strings.Contains(b, "from-eco") {
		t.Fatalf("line 别名：%d %s", c, b)
	}
	// 管理员能看到实际渠道名（仍不含上游模型名）
	c, b = send(e.tok, map[string]any{"routeGroupId": gEco})
	if c != 200 || !strings.Contains(b, `"channel":"EconomyY"`) || strings.Contains(b, "up-eco-secret") {
		t.Fatalf("管理员 SSE：%d %s", c, b)
	}
	// 管理员可以用不允许用户选择的线路
	if c, b := send(e.tok, map[string]any{"routeGroupId": gSecret}); c != 200 || !strings.Contains(b, "from-eco") {
		t.Fatalf("管理员用 secret：%d %s", c, b)
	}

	// 4) 无权 / 不可用
	for _, g := range []string{gSecret, gPlan, "00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		c, b := send(user, map[string]any{"routeGroupId": g})
		wantErr(t, "无权线路 "+g, c, []byte(b), 403, "route.line_not_allowed")
	}
	c, b = send(user, map[string]any{"routeGroupId": gEmpty})
	wantErr(t, "线路里没有该模型", c, []byte(b), 409, "route.line_unavailable")
	if !strings.Contains(b, "请换一条线路或选自动") {
		t.Fatalf("中文提示：%s", b)
	}
	// 线路停用也是 409；lineFallback 回退到自动
	_, _ = e.call("PATCH", api5+"/platform/route-groups/"+gEco, e.tok, map[string]any{"enabled": false})
	c, b = send(user, map[string]any{"routeGroupId": gEco})
	wantErr(t, "停用的线路", c, []byte(b), 409, "route.line_unavailable")
	_, _ = e.call("PATCH", api5+"/platform/route-groups/"+gEco, e.tok, map[string]any{"enabled": true})
	c, b = send(user, map[string]any{"routeGroupId": gEmpty, "lineFallback": true})
	if c != 200 || !strings.Contains(b, "from-fast") || !strings.Contains(b, `"source":"fallback"`) {
		t.Fatalf("lineFallback：%d %s", c, b)
	}
	// 线路里该模型的路由全部不可用（渠道停用）→ 409，不悄悄换线路
	_, _ = e.s.DB.Exec(ctx, `UPDATE channels SET status='disabled' WHERE id=$1`, chE)
	c, b = send(user, map[string]any{"routeGroupId": gEco})
	wantErr(t, "渠道停用", c, []byte(b), 409, "route.line_unavailable")
	if m, _ := modelOf(user, "gpt-6.1"); len(m.Lines) != 2 || m.Lines[1].Available {
		t.Fatalf("available 应为 false：%+v", m)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE channels SET status='active' WHERE id=$1`, chE)

	// 5) 用户偏好 modelLines：校验、生效、显式优先
	put := func(tok string, ml map[string]string) (int, []byte) {
		return e.call("PUT", api5+"/me/preferences", tok, map[string]any{"modelLines": ml})
	}
	for _, bad := range []map[string]string{{"gpt-6.1": gSecret}, {"gpt-6.1": gPlan}, {"gpt-6.1": gEmpty}, {"no-such-model": gEco}, {"gpt-6.1": "x"}} {
		if c, b := put(user, bad); c != 400 {
			t.Fatalf("偏好 %v 应 400：%d %s", bad, c, b)
		}
	}
	if c, b := put(user, map[string]string{"gpt-6.1": gEco, "solo": "auto"}); c != 204 {
		t.Fatalf("保存偏好：%d %s", c, b)
	}
	prefs := jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", user, nil))).Preferences
	if ml, _ := prefs["modelLines"].(map[string]any); ml["gpt-6.1"] != gEco || ml["solo"] != "auto" {
		t.Fatalf("GET /me modelLines：%v", prefs)
	}
	if m, _ := modelOf(user, "gpt-6.1"); m.DefaultLine == nil || *m.DefaultLine != gEco || !m.Lines[1].IsDefault || m.Lines[0].IsDefault {
		t.Fatalf("偏好后的 defaultLine：%+v", m)
	}
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-eco") || !strings.Contains(b, `"source":"user"`) {
		t.Fatalf("偏好生效：%d %s", c, b)
	}
	if c, b := send(user, map[string]any{"routeGroupId": gFast}); c != 200 || !strings.Contains(b, "from-fast") {
		t.Fatalf("显式优先于偏好：%d %s", c, b)
	}
	if c, b := send(user, map[string]any{"routeGroupId": "auto"}); c != 200 || !strings.Contains(b, "from-fast") || !strings.Contains(b, `"id":"auto"`) {
		t.Fatalf("显式 auto：%d %s", c, b)
	}

	// 6) 管理员默认线路：校验；用户偏好 > 管理员默认 > 自动
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, e.tok, map[string]any{"defaultRouteGroupId": "00000000-0000-4000-8000-000000000000"}); c != 400 {
		t.Fatalf("不存在的默认线路应 400：%d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, e.tok, map[string]any{"defaultRouteGroupId": gSecret}); c != 204 {
		t.Fatalf("设默认线路：%d %s", c, b)
	}
	pm := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", e.tok, nil)))
	found := false
	for _, x := range pm.Data {
		found = found || (x["id"] == mid && x["defaultRouteGroupId"] == gSecret)
	}
	if !found {
		t.Fatal("管理端模型列表应回显 defaultRouteGroupId")
	}
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-eco") || !strings.Contains(b, `"source":"user"`) {
		t.Fatalf("偏好优先于管理员默认：%d %s", c, b)
	}
	_, _ = put(user, map[string]string{"gpt-6.1": ""}) // 清除偏好
	// 管理员默认线路即使不允许用户选择，也出现在该模型的线路里（标为默认）
	if m, _ := modelOf(user, "gpt-6.1"); m.DefaultLine == nil || *m.DefaultLine != gSecret || ids(m.Lines) != gFast+","+gEco+","+gSecret {
		t.Fatalf("管理员默认：%+v", m)
	}
	fastBefore := fast.hits.Load()
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-eco") || !strings.Contains(b, `"source":"model"`) || fast.hits.Load() != fastBefore {
		t.Fatalf("管理员默认生效：%d %s", c, b)
	}
	_, _ = put(user, map[string]string{"gpt-6.1": "auto"})
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-fast") {
		t.Fatalf("偏好 auto 优先于管理员默认：%d %s", c, b)
	}

	// 7) 后台任务：不用用户偏好与请求里的线路，但管理员默认线路生效
	_, _ = e.call("PATCH", api5+"/platform/models/"+mid, e.tok, map[string]any{"defaultRouteGroupId": gFast})
	_, _ = put(user, map[string]string{"gpt-6.1": gEco})
	bg := func() {
		t.Helper()
		chat := newChat5(e.env, user)
		res, fail := e.s.generate(ctx, genReq{Claims: &auth.Claims{UserID: me.ID, OrgID: userOrg}, ChatID: chat,
			In: sendReq{Text: "bg", Model: "gpt-6.1", RouteGroupID: gEco}, Background: true}, func() emitter { return discardSink{} })
		if fail != nil || res.Status != "done" {
			t.Fatalf("后台：%v %+v", fail, res)
		}
	}
	fastBefore, ecoBefore = fast.hits.Load(), eco.hits.Load()
	bg()
	if fast.hits.Load() != fastBefore+1 || eco.hits.Load() != ecoBefore {
		t.Fatalf("后台应走管理员默认（fast）：fast+%d eco+%d", fast.hits.Load()-fastBefore, eco.hits.Load()-ecoBefore)
	}
	if g := lastLine(); g == nil || *g != gFast {
		t.Fatalf("后台用量 route_group_id：%v", g)
	}
	// 没有管理员默认时后台走自动（后台按 code 用途 → eco），同样不看偏好
	_, _ = e.call("PATCH", api5+"/platform/models/"+mid, e.tok, map[string]any{"defaultRouteGroupId": nil})
	_, _ = put(user, map[string]string{"gpt-6.1": gFast})
	fastBefore, ecoBefore = fast.hits.Load(), eco.hits.Load()
	bg()
	if eco.hits.Load() != ecoBefore+1 || fast.hits.Load() != fastBefore {
		t.Fatalf("后台无默认应走自动（eco）：fast+%d eco+%d", fast.hits.Load()-fastBefore, eco.hits.Load()-ecoBefore)
	}
	_, _ = put(user, map[string]string{"gpt-6.1": ""})

	// 8) userSelectable 开关
	_, _ = e.call("PATCH", api5+"/platform/route-groups/"+gEco, e.tok, map[string]any{"userSelectable": false})
	if m, _ := modelOf(user, "gpt-6.1"); ids(m.Lines) != gFast {
		t.Fatalf("关闭 userSelectable 后：%+v", m)
	}
	c, b = send(user, map[string]any{"routeGroupId": gEco})
	wantErr(t, "关闭 userSelectable 后", c, []byte(b), 403, "route.line_not_allowed")
	_, _ = e.call("PATCH", api5+"/platform/route-groups/"+gEco, e.tok, map[string]any{"userSelectable": true})
	// 套餐限定：用户订阅了该套餐后可见可选
	e.subscribe(t, me.ID, otherPlan)
	if m, _ := modelOf(user, "gpt-6.1"); !strings.Contains(ids(m.Lines), gPlan) {
		t.Fatalf("订阅后应看到专享线路：%+v", m)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM subscriptions WHERE user_id=$1`, me.ID)

	// 9) 平台设置 line_select 关闭：用户侧不可选（不返回 lines，请求里的线路与偏好被忽略），管理员仍可
	_, _ = put(user, map[string]string{"gpt-6.1": gEco})
	if c, b := e.call("PUT", api5+"/platform/settings/line_select", e.tok, map[string]any{"enabled": "no"}); c != 400 {
		t.Fatalf("非法设置应 400：%d %s", c, b)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/line_select", e.tok, map[string]any{"enabled": false}); c != 204 {
		t.Fatalf("关闭线路选择：%d %s", c, b)
	}
	if _, raw := modelOf(user, "gpt-6.1"); strings.Contains(raw, `"lines"`) || strings.Contains(raw, `"defaultLine"`) {
		t.Fatalf("关闭后不应返回 lines：%s", raw)
	}
	if am, _ := modelOf(e.tok, "gpt-6.1"); len(am.Lines) == 0 {
		t.Fatal("管理员仍应看到 lines")
	}
	if c, b := send(user, map[string]any{"routeGroupId": gEco}); c != 200 || !strings.Contains(b, "from-fast") {
		t.Fatalf("关闭后显式线路应被忽略：%d %s", c, b)
	}
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-fast") {
		t.Fatalf("关闭后偏好应被忽略：%d %s", c, b)
	}
	if c, b := put(user, map[string]string{"gpt-6.1": gFast}); c != 400 {
		t.Fatalf("关闭后保存偏好应 400：%d %s", c, b)
	}
	if c, b := send(e.tok, map[string]any{"routeGroupId": gEco}); c != 200 || !strings.Contains(b, "from-eco") {
		t.Fatalf("关闭后管理员仍可选：%d %s", c, b)
	}
	_, _ = e.call("PUT", api5+"/platform/settings/line_select", e.tok, map[string]any{"enabled": true})

	// 10) 按线路统计花费
	rk := jsonOf[struct {
		By   string
		Data []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/usage/ranking?by=line", e.tok, nil)))
	var labels []string
	for _, r := range rk.Data {
		labels = append(labels, r["line"].(string))
	}
	if rk.By != "line" || !strings.Contains(strings.Join(labels, ","), "经济") || !strings.Contains(strings.Join(labels, ","), "自动") {
		t.Fatalf("按线路排行：%+v", rk)
	}

	// 11) 删除线路：模型默认线路置空，偏好里的失效线路被忽略（走自动）
	_, _ = e.call("PATCH", api5+"/platform/models/"+mid, e.tok, map[string]any{"defaultRouteGroupId": gEco})
	if c, _ := e.call("DELETE", api5+"/platform/route-groups/"+gEco, e.tok, nil); c != 204 {
		t.Fatalf("删除线路：%d", c)
	}
	var dl *string
	_ = e.s.DB.QueryRow(ctx, `SELECT default_route_group_id::text FROM models WHERE id=$1`, mid).Scan(&dl)
	if dl != nil {
		t.Fatalf("删除后默认线路应置空：%v", *dl)
	}
	if c, b := send(user, nil); c != 200 || !strings.Contains(b, "from-fast") || !strings.Contains(b, `"source":"auto"`) {
		t.Fatalf("失效偏好应被忽略：%d %s", c, b)
	}
}

func TestAutoSplitCreateLines(t *testing.T) {
	e := newREnv(t)
	a := okUp(t, "a")
	b := okUp(t, "b")
	chA := e.channel(t, "Daily", a.srv.URL)
	chB := e.channel(t, "Long", b.srv.URL)
	body := map[string]any{"chatChannelId": chA, "codeChannelId": chB, "createLines": true, "dryRun": true}
	type resp struct {
		Lines []struct{ ID, Name, Label, Action, Role string }
	}
	dr := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if len(dr.Lines) != 2 || dr.Lines[0].Action != "would_create" || dr.Lines[0].Label != "快速" || dr.Lines[1].Label != "经济" {
		t.Fatalf("dryRun：%+v", dr)
	}
	var n int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM route_groups`).Scan(&n)
	if n != 0 {
		t.Fatal("dryRun 不应建线路")
	}
	body["dryRun"] = false
	ap := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if len(ap.Lines) != 2 || ap.Lines[0].Action != "created" || ap.Lines[0].Role != "chat" || ap.Lines[1].Action != "created" {
		t.Fatalf("应用：%+v", ap)
	}
	var sel bool
	var label string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT user_selectable, label FROM route_groups WHERE id=$1`, ap.Lines[0].ID).Scan(&sel, &label)
	if sel || label != "快速" {
		t.Fatalf("新建线路默认不允许用户选择：%v %s", sel, label)
	}
	again := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if again.Lines[0].Action != "reused" || again.Lines[0].ID != ap.Lines[0].ID || again.Lines[1].ID != ap.Lines[1].ID {
		t.Fatalf("复用：%+v", again)
	}
	// 默认关：不带 createLines 不建线路
	delete(body, "createLines")
	if r := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body))); len(r.Lines) != 0 {
		t.Fatalf("默认不应建线路：%+v", r)
	}
}
