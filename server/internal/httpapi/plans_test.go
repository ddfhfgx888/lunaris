package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

// ---------- 辅助 ----------

func (e *rEnv) mkPlan(t *testing.T, body map[string]any) string {
	t.Helper()
	code, b := e.call("POST", api5+"/platform/plans", e.tok, body)
	if code != 201 {
		t.Fatalf("创建套餐: %d %s", code, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (e *rEnv) patchPlan(t *testing.T, id string, body map[string]any) (int, []byte) {
	t.Helper()
	return e.call("PATCH", api5+"/platform/plans/"+id, e.tok, body)
}

func (e *rEnv) subscribe(t *testing.T, uid, planID string) {
	t.Helper()
	if _, err := e.s.DB.Exec(t.Context(), `INSERT INTO subscriptions (user_id, plan_id, ends_at) VALUES ($1,$2,now()+interval '3 days')`, uid, planID); err != nil {
		t.Fatal(err)
	}
}

type mePlanT struct {
	ID        string
	Name      string
	EndsAt    *time.Time
	IsDefault bool
	Limits    map[string]int
	Features  map[string]bool
	Usage     struct {
		Projects       int
		StorageMB      float64
		ScheduledTasks int
		APIKeys        int
		Concurrent     int
	}
}

func (e *rEnv) mePlan(t *testing.T, tok string) mePlanT {
	t.Helper()
	code, b := e.call("GET", api5+"/me/plan", tok, nil)
	if code != 200 {
		t.Fatalf("/me/plan: %d %s", code, b)
	}
	return jsonOf[mePlanT](b)
}

func wantErr(t *testing.T, what string, code int, b []byte, status int, errc string) {
	t.Helper()
	if code != status || errCode(b) != errc {
		t.Fatalf("%s: 期望 %d %s，得到 %d %s", what, status, errc, code, b)
	}
}

// ---------- 管理接口 ----------

func TestPlanAdminAPI(t *testing.T) {
	e := newREnv(t)
	id := e.mkPlan(t, map[string]any{
		"name": "Pro", "description": "专业版", "creditsPerCycle": 5000, "cycleDays": 30, "allowedModels": []string{"a", "b", "a"},
		"rateLimitRpm": 60, "concurrency": 2,
		"limits":   map[string]any{"maxProjects": 5, "maxStorageMB": 100, "maxFileMB": 10, "maxScheduledTasks": 3, "maxApiKeys": 2},
		"features": map[string]any{"webSearch": false},
	})
	type planT struct {
		ID, Name, Description string
		IsDefault             bool
		CreditsPerCycle       int64
		CycleDays             int
		AllowedModels         []string
		RateLimitRpm          int
		Concurrency           int
		Limits                map[string]int
		Features              map[string]bool
		Subscribers           int
	}
	list := func() []planT {
		return jsonOf[struct{ Data []planT }](mustBody(e.call("GET", api5+"/platform/plans", e.tok, nil))).Data
	}
	ps := list()
	if len(ps) != 1 {
		t.Fatalf("应有 1 个套餐: %+v", ps)
	}
	p := ps[0]
	if p.ID != id || p.Name != "Pro" || p.Description != "专业版" || p.CreditsPerCycle != 5000 || p.RateLimitRpm != 60 || p.Concurrency != 2 ||
		len(p.AllowedModels) != 2 || p.Limits["maxProjects"] != 5 || p.Limits["maxStorageMB"] != 100 || p.Limits["maxFileMB"] != 10 ||
		p.Limits["maxScheduledTasks"] != 3 || p.Limits["maxApiKeys"] != 2 {
		t.Fatalf("字段不符: %+v", p)
	}
	if len(p.Features) != 17 || !p.Features["codeAgent"] || p.Features["webSearch"] || !p.Features["code"] || !p.Features["memory"] || !p.Features["scheduledTasks"] ||
		!p.Features["remoteControl"] || p.Features["remoteWrite"] {
		t.Fatalf("功能开关缺省应全部开启（远程写入缺省关闭，只读远程缺省开启），仅 webSearch 关闭: %+v", p.Features)
	}

	// 局部更新：只改传入的字段，features 逐项合并
	if code, b := e.patchPlan(t, id, map[string]any{"name": "Pro+", "limits": map[string]any{"maxProjects": 9}, "features": map[string]any{"code": false}}); code != 200 {
		t.Fatalf("PATCH: %d %s", code, b)
	}
	p = list()[0]
	if p.Name != "Pro+" || p.Limits["maxProjects"] != 9 || p.Limits["maxStorageMB"] != 100 || p.Features["code"] || p.Features["webSearch"] || p.Concurrency != 2 {
		t.Fatalf("局部更新结果不对: %+v", p)
	}
	if code, b := e.patchPlan(t, "00000000-0000-0000-0000-000000000000", map[string]any{"name": "x"}); code != 404 || errCode(b) != "plan.not_found" {
		t.Fatalf("不存在应 404: %d %s", code, b)
	}

	// 范围校验
	for name, body := range map[string]map[string]any{
		"单文件超过硬上限": {"limits": map[string]any{"maxFileMB": 21}},
		"负数":       {"limits": map[string]any{"maxProjects": -1}},
		"并发过大":     {"concurrency": 1001},
		"周期天数 0":   {"cycleDays": 0},
		"未知开关":     {"features": map[string]any{"nope": true}},
		"空名称":      {"name": "  "},
		"积分为负":     {"creditsPerCycle": -1},
	} {
		if code, b := e.patchPlan(t, id, body); code != 400 || errCode(b) != "plan.invalid" {
			t.Fatalf("%s 应 400 plan.invalid: %d %s", name, code, b)
		}
	}
	if code, b := e.call("POST", api5+"/platform/plans", e.tok, map[string]any{"description": "no name"}); code != 400 {
		t.Fatalf("缺名称应 400: %d %s", code, b)
	}

	// 默认套餐最多一个：后设置的顶掉先前的
	d1 := e.mkPlan(t, map[string]any{"name": "D1", "isDefault": true})
	d2 := e.mkPlan(t, map[string]any{"name": "D2"})
	if code, b := e.patchPlan(t, d2, map[string]any{"isDefault": true}); code != 200 {
		t.Fatalf("设默认: %d %s", code, b)
	}
	defaults := 0
	for _, x := range list() {
		if x.IsDefault {
			defaults++
			if x.ID != d2 {
				t.Fatalf("默认套餐应是 D2: %+v", x)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("默认套餐应恰好 1 个，得到 %d", defaults)
	}

	// 复制：字段全带上，名称加后缀，不继承默认
	code, b := e.call("POST", api5+"/platform/plans/"+d2+"/duplicate", e.tok, nil)
	if code != 201 {
		t.Fatalf("duplicate: %d %s", code, b)
	}
	dup := jsonOf[planT](b)
	if dup.ID == d2 || dup.IsDefault || dup.Name != "D2（副本）" {
		t.Fatalf("副本不对: %+v", dup)
	}
	code, b = e.call("POST", api5+"/platform/plans/"+id+"/duplicate", e.tok, nil)
	cp := jsonOf[planT](b)
	if code != 201 || cp.Limits["maxFileMB"] != 10 || cp.Features["code"] || cp.Concurrency != 2 || len(cp.AllowedModels) != 2 || cp.CreditsPerCycle != 5000 {
		t.Fatalf("副本应复制全部字段: %d %+v", code, cp)
	}
	if code, b := e.call("POST", api5+"/platform/plans/00000000-0000-0000-0000-000000000000/duplicate", e.tok, nil); code != 404 {
		t.Fatalf("复制不存在的套餐应 404: %d %s", code, b)
	}

	// 删除：有订阅的套餐 409 plan.in_use；有兑换码批次引用的也一样
	uid, _ := e.userOrg(t)
	e.subscribe(t, uid, d1)
	if code, b := e.call("DELETE", api5+"/platform/plans/"+d1, e.tok, nil); code != 409 || errCode(b) != "plan.in_use" {
		t.Fatalf("有订阅应 409 plan.in_use: %d %s", code, b)
	}
	if code, b := e.call("POST", api5+"/platform/redeem-batches", e.tok, map[string]any{"name": "b", "type": "plan", "planId": id, "planDays": 30, "count": 1, "maxUses": 1}); code != 201 {
		t.Fatalf("兑换码批次: %d %s", code, b)
	}
	if code, b := e.call("DELETE", api5+"/platform/plans/"+id, e.tok, nil); code != 409 || errCode(b) != "plan.in_use" {
		t.Fatalf("被兑换码引用应 409 plan.in_use: %d %s", code, b)
	}
	if code, _ := e.call("DELETE", api5+"/platform/plans/"+dup.ID, e.tok, nil); code != 204 {
		t.Fatalf("未使用的套餐应可删除: %d", code)
	}
	if code, b := e.call("DELETE", api5+"/platform/plans/"+dup.ID, e.tok, nil); code != 404 {
		t.Fatalf("重复删除应 404: %d %s", code, b)
	}
	// 非平台管理员无权管理套餐
	bob := extUser(t, e.env, e.tok, "b@x.com")
	if code, _ := e.call("GET", api5+"/platform/plans", bob, nil); code != 403 {
		t.Fatalf("普通用户应 403: %d", code)
	}
}

// ---------- 默认套餐 / 无默认套餐 ----------

func TestPlanDefaultAndNoDefault(t *testing.T) {
	e := newREnv(t)
	uid, _ := e.userOrg(t)
	bob := extUser(t, e.env, e.tok, "b@x.com")

	// 没有默认套餐、没有订阅：不限制，旧行为不变
	mp := e.mePlan(t, bob)
	if mp.Name != "" || mp.IsDefault || len(mp.Features) != 17 {
		t.Fatalf("无套餐的 /me/plan: %+v", mp)
	}
	for k, v := range mp.Features {
		if v == planFeatureDefaultOff[k] {
			t.Fatalf("无套餐时功能 %s 应开启（远程控制缺省关闭）: %v", k, v)
		}
	}
	for _, v := range mp.Limits {
		if v != 0 {
			t.Fatalf("无套餐时限制应全为 0: %+v", mp.Limits)
		}
	}
	for i := 0; i < 3; i++ {
		if code, b := e.call("POST", api5+"/projects", bob, map[string]any{"name": fmt.Sprintf("p%d", i)}); code != 201 {
			t.Fatalf("无默认套餐不应限制项目数: %d %s", code, b)
		}
	}
	if code, b := e.call("POST", api5+"/api-keys", bob, map[string]any{"name": "k"}); code != 201 {
		t.Fatalf("无默认套餐应可创建 API Key: %d %s", code, b)
	}

	// 设置默认套餐：没有有效订阅的用户使用它
	def := e.mkPlan(t, map[string]any{"name": "免费版", "isDefault": true, "limits": map[string]any{"maxProjects": 3, "maxApiKeys": 1},
		"features": map[string]any{"scheduledTasks": false}, "concurrency": 4})
	mp = e.mePlan(t, bob)
	if mp.Name != "免费版" || !mp.IsDefault || mp.EndsAt != nil || mp.Limits["maxProjects"] != 3 || mp.Features["scheduledTasks"] || !mp.Features["webSearch"] {
		t.Fatalf("默认套餐应生效: %+v", mp)
	}
	if mp.Usage.Projects != 3 || mp.Usage.APIKeys != 1 {
		t.Fatalf("usage 不对: %+v", mp.Usage)
	}
	if code, b := e.call("POST", api5+"/projects", bob, map[string]any{"name": "p4"}); code != 403 || errCode(b) != "plan.limit_reached" {
		t.Fatalf("超过默认套餐项目数应 403 plan.limit_reached: %d %s", code, b)
	}
	if code, b := e.call("POST", api5+"/api-keys", bob, map[string]any{"name": "k2"}); code != 403 || errCode(b) != "plan.limit_reached" {
		t.Fatalf("超过默认套餐 Key 数应 403: %d %s", code, b)
	}
	if code, b := e.call("POST", api5+"/tasks", bob, map[string]any{"name": "t", "prompt": "p", "model": "m", "schedule": map[string]any{"kind": "daily", "time": "08:00"}}); code != 403 || errCode(b) != "plan.feature_disabled" {
		t.Fatalf("默认套餐关闭了定时任务: %d %s", code, b)
	}

	// 有效订阅的套餐优先于默认套餐；订阅过期后回到默认套餐
	pro := e.mkPlan(t, map[string]any{"name": "Pro"}) // 不限
	bobID := ""
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email='b@x.com'`).Scan(&bobID)
	e.subscribe(t, bobID, pro)
	mp = e.mePlan(t, bob)
	if mp.Name != "Pro" || mp.IsDefault || mp.EndsAt == nil || mp.ID != pro {
		t.Fatalf("订阅套餐应优先: %+v", mp)
	}
	if code, b := e.call("POST", api5+"/projects", bob, map[string]any{"name": "p4"}); code != 201 {
		t.Fatalf("Pro 不限项目数: %d %s", code, b)
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE subscriptions SET ends_at=now()-interval '1 minute'`)
	if mp = e.mePlan(t, bob); mp.Name != "免费版" {
		t.Fatalf("订阅过期后回到默认套餐: %+v", mp)
	}

	// 取消默认后恢复不限制；管理员（也没有订阅）同样受默认套餐约束
	_ = uid
	if code, b := e.patchPlan(t, def, map[string]any{"isDefault": false}); code != 200 {
		t.Fatalf("取消默认: %d %s", code, b)
	}
	if code, b := e.call("POST", api5+"/projects", bob, map[string]any{"name": "p5"}); code != 201 {
		t.Fatalf("取消默认后不应再限制: %d %s", code, b)
	}
	if mp = e.mePlan(t, bob); mp.Name != "" {
		t.Fatalf("取消默认后 /me/plan 应为空: %+v", mp)
	}
}

// ---------- 数量与容量限制 ----------

func TestPlanLimits(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "demo", ch, nil)
	uid, _ := e.userOrg(t)
	pid := e.mkPlan(t, map[string]any{"name": "L", "limits": map[string]any{
		"maxProjects": 2, "maxStorageMB": 1, "maxFileMB": 1, "maxScheduledTasks": 1, "maxApiKeys": 1}})
	e.subscribe(t, uid, pid)

	// 项目数
	for i := 0; i < 2; i++ {
		if code, b := e.call("POST", api5+"/projects", e.tok, map[string]any{"name": fmt.Sprintf("p%d", i)}); code != 201 {
			t.Fatalf("项目 %d: %d %s", i, code, b)
		}
	}
	code, b := e.call("POST", api5+"/projects", e.tok, map[string]any{"name": "p3"})
	wantErr(t, "项目数上限", code, b, 403, "plan.limit_reached")
	if lim := jsonOf[struct {
		Limit string
		Max   int
	}](b); lim.Limit != "maxProjects" || lim.Max != 2 {
		t.Fatalf("应指出是哪项限制和上限: %s", b)
	}

	// 单文件大小：1MB 上限
	code, b = e.upload(api5+"/files", e.tok, "big.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 1<<20+1))
	wantErr(t, "单文件上限", code, b, 403, "plan.limit_reached")
	if jsonOf[struct{ Limit string }](b).Limit != "maxFileMB" {
		t.Fatalf("应指出 maxFileMB: %s", b)
	}
	// 总容量：1MB 上限，先传 600KB 再传 600KB
	if code, b = e.upload(api5+"/files", e.tok, "a.bin", "application/octet-stream", bytes.Repeat([]byte("a"), 600<<10)); code != 201 {
		t.Fatalf("第一个文件: %d %s", code, b)
	}
	code, b = e.upload(api5+"/files", e.tok, "b.bin", "application/octet-stream", bytes.Repeat([]byte("b"), 600<<10))
	wantErr(t, "总容量上限", code, b, 403, "plan.limit_reached")
	if jsonOf[struct{ Limit string }](b).Limit != "maxStorageMB" {
		t.Fatalf("应指出 maxStorageMB: %s", b)
	}
	// 项目文件走同一套限制
	pj := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/projects", e.tok, nil)))
	_ = pj
	var projID string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM projects LIMIT 1`).Scan(&projID)
	code, b = e.upload(api5+"/projects/"+projID+"/files", e.tok, "c.bin", "application/octet-stream", bytes.Repeat([]byte("c"), 600<<10))
	wantErr(t, "项目文件容量", code, b, 403, "plan.limit_reached")

	// 定时任务数
	task := map[string]any{"name": "t", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00", "tz": "UTC"}}
	if code, b = e.call("POST", api5+"/tasks", e.tok, task); code != 201 {
		t.Fatalf("第一个任务: %d %s", code, b)
	}
	code, b = e.call("POST", api5+"/tasks", e.tok, task)
	wantErr(t, "定时任务上限", code, b, 403, "plan.limit_reached")

	// API Key 数
	if code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k1"}); code != 201 {
		t.Fatalf("第一个 Key: %d %s", code, b)
	}
	code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k2"})
	wantErr(t, "API Key 上限", code, b, 403, "plan.limit_reached")
	// 撤销后释放名额
	keys := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api5+"/api-keys", e.tok, nil))).Data
	if c, _ := e.call("DELETE", api5+"/api-keys/"+keys[0].ID, e.tok, nil); c != 204 {
		t.Fatalf("撤销 Key: %d", c)
	}
	if code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k3"}); code != 201 {
		t.Fatalf("撤销后应可再建: %d %s", code, b)
	}

	// /me/plan 的 usage
	mp := e.mePlan(t, e.tok)
	if mp.Usage.Projects != 2 || mp.Usage.ScheduledTasks != 1 || mp.Usage.APIKeys != 1 || mp.Usage.StorageMB < 0.5 || mp.Usage.StorageMB > 0.7 {
		t.Fatalf("usage 不对: %+v", mp.Usage)
	}

	// 放宽限制立刻生效；maxFileMB=0 时仍受服务端 20MB 硬上限
	if code, b := e.patchPlan(t, pid, map[string]any{"limits": map[string]any{"maxProjects": 0, "maxStorageMB": 0, "maxFileMB": 0}}); code != 200 {
		t.Fatalf("放宽: %d %s", code, b)
	}
	if code, b = e.call("POST", api5+"/projects", e.tok, map[string]any{"name": "p3"}); code != 201 {
		t.Fatalf("0 = 不限: %d %s", code, b)
	}
	if code, b = e.upload(api5+"/files", e.tok, "big.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 2<<20)); code != 201 {
		t.Fatalf("不限单文件时 2MB 应可上传: %d %s", code, b)
	}
	if code, b = e.upload(api5+"/files", e.tok, "huge.bin", "application/octet-stream", bytes.Repeat([]byte("x"), (20<<20)+(100<<10))); code != 413 || errCode(b) != "file.too_large" {
		t.Fatalf("超过 20MB 硬上限应 413: %d %s", code, b)
	}
}

// ---------- 功能开关：显式调用类接口返回 403 ----------

func TestPlanFeatureGates(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "demo", ch, nil)
	uid, _ := e.userOrg(t)
	off := map[string]any{}
	for _, k := range planFeatureOrder {
		off[k] = false
	}
	pid := e.mkPlan(t, map[string]any{"name": "Locked", "features": off})
	e.subscribe(t, uid, pid)

	disabled := func(what string, code int, b []byte, feature string) {
		t.Helper()
		wantErr(t, what, code, b, 403, "plan.feature_disabled")
		if jsonOf[struct{ Feature string }](b).Feature != feature {
			t.Fatalf("%s: 应指出功能 %s: %s", what, feature, b)
		}
	}
	// 消息指出是哪个功能
	code, b := e.call("POST", api5+"/chats", e.tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "local", "cwd": "/tmp"}})
	disabled("Code 会话", code, b, "code")
	if msg := jsonOf[apiError](b).Message; msg != "当前套餐不包含Code 会话" {
		t.Fatalf("消息不对: %q", msg)
	}
	code, b = e.upload(api5+"/transcribe", e.tok, "a.wav", "audio/wav", []byte("RIFFxxxx"))
	disabled("听写", code, b, "transcribe")
	code, b = e.call("POST", api5+"/speech", e.tok, map[string]any{"text": "hi"})
	disabled("朗读", code, b, "speech")
	code, b = e.call("POST", api5+"/artifacts/"+newChat5(e.env, e.tok)+"/x/share", e.tok, map[string]any{"email": "b@x.com"})
	disabled("产物分享", code, b, "artifactShare")
	code, b = e.call("POST", api5+"/mcp", e.tok, map[string]any{"name": "m", "url": "http://127.0.0.1:1/mcp"})
	disabled("MCP", code, b, "mcp")
	code, b = e.upload(api5+"/skills", e.tok, "s.md", "text/markdown", []byte("---\nname: s\ndescription: d\n---\nhi"))
	disabled("技能上传", code, b, "skills")
	code, b = e.upload(api5+"/skills/scan", e.tok, "s.md", "text/markdown", []byte("---\nname: s\ndescription: d\n---\nhi"))
	disabled("技能扫描", code, b, "skills")
	code, b = e.call("POST", api5+"/tasks", e.tok, map[string]any{"name": "t", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00"}})
	disabled("定时任务", code, b, "scheduledTasks")
	code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k"})
	disabled("创建 Key", code, b, "apiAccess")
	// 研究模式是对话请求里的显式开关
	code, sb := e.send("demo", map[string]any{"research": true})
	wantErr(t, "研究模式", code, []byte(sb), 403, "plan.feature_disabled")

	// 开放 API：已有的 Key 也不能再用
	if c, _ := e.s.DB.Exec(t.Context(), `UPDATE plans SET features = features || '{"apiAccess": true}'`); c.RowsAffected() != 1 {
		t.Fatal("更新套餐")
	}
	code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k"})
	if code != 201 {
		t.Fatalf("开启后应可创建: %d %s", code, b)
	}
	key := jsonOf[struct{ Key string }](b).Key
	if c, _ := e.call("GET", "/v1/models", key, nil); c != 200 {
		t.Fatalf("开启 apiAccess 后 /v1 应可用: %d", c)
	}
	if code, b := e.patchPlan(t, pid, map[string]any{"features": map[string]any{"apiAccess": false}}); code != 200 {
		t.Fatal(b)
	}
	code, b = e.call("GET", "/v1/models", key, nil)
	if code != 403 || jsonOf[struct{ Error struct{ Code string } }](b).Error.Code != "plan.feature_disabled" {
		t.Fatalf("关闭 apiAccess 后 /v1 应 403: %d %s", code, b)
	}
	code, b = e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	if code != 403 {
		t.Fatalf("/v1/chat/completions 应 403: %d %s", code, b)
	}

	// 重新开启全部功能后，同样的调用不再被套餐拒绝
	on := map[string]any{}
	for _, k := range planFeatureOrder {
		on[k] = true
	}
	e.patchPlan(t, pid, map[string]any{"features": on})
	code, b = e.call("POST", api5+"/tasks", e.tok, map[string]any{"name": "t", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00"}})
	if code != 201 {
		t.Fatalf("开启后应可创建任务: %d %s", code, b)
	}
}

// ---------- 功能开关：对话里被关闭的工具静默不提供 ----------

func TestPlanToolsSilentlyOmitted(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "demo", ch, nil)
	uid, _ := e.userOrg(t)
	if code, b := e.call("POST", api5+"/platform/search-providers", e.tok, map[string]any{"type": "tavily", "baseUrl": up.srv.URL, "keys": []string{"k"}}); code != 201 {
		t.Fatalf("搜索服务: %d %s", code, b)
	}
	toolNames := func() map[string]bool {
		out := map[string]bool{}
		body := up.last()
		ts, _ := body["tools"].([]any)
		for _, x := range ts {
			if f, _ := x.(map[string]any)["function"].(map[string]any); f != nil {
				out[fmt.Sprint(f["name"])] = true
			}
		}
		return out
	}
	send := func() map[string]bool {
		t.Helper()
		code, b := e.send("demo", map[string]any{"tools": []string{"web_search"}})
		if code != 200 {
			t.Fatalf("对话不应因工具被关闭而报错: %d %s", code, b)
		}
		return toolNames()
	}
	// 无套餐：联网搜索与记忆工具都提供
	if n := send(); !n["web_search"] || !n["memory_save"] {
		t.Fatalf("默认应提供 web_search / memory_save: %v", n)
	}
	pid := e.mkPlan(t, map[string]any{"name": "NoTools", "features": map[string]any{"webSearch": false, "memory": false}})
	e.subscribe(t, uid, pid)
	if n := send(); n["web_search"] || n["memory_save"] || n["search_past_chats"] {
		t.Fatalf("套餐关闭后不应提供这些工具: %v", n)
	}
	// 只关联网搜索
	e.patchPlan(t, pid, map[string]any{"features": map[string]any{"memory": true}})
	if n := send(); n["web_search"] || !n["memory_save"] {
		t.Fatalf("只应去掉 web_search: %v", n)
	}
}

// ---------- 并发 ----------

func TestPlanConcurrency(t *testing.T) {
	e := newREnv(t)
	release := make(chan struct{})
	var once sync.Once
	started := make(chan struct{}, 8)
	up := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		started <- struct{}{}
		<-release
		sseChunks(w, `{"choices":[{"delta":{"content":"ok"}}]}`, `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	})
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "demo", ch, nil)
	uid, _ := e.userOrg(t)
	pid := e.mkPlan(t, map[string]any{"name": "C1", "concurrency": 1})
	e.subscribe(t, uid, pid)

	done := make(chan int, 1)
	go func() {
		code, _ := e.send("demo", nil)
		done <- code
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("第一个生成没有开始")
	}
	if mp := e.mePlan(t, e.tok); mp.Usage.Concurrent != 1 {
		t.Fatalf("进行中的生成应计入 usage.concurrent: %+v", mp.Usage)
	}
	code, b := e.send("demo", nil)
	wantErr(t, "并发上限", code, []byte(b), 429, "plan.concurrency")

	// /v1 也受并发限制
	_, kb := e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k"})
	key := jsonOf[struct{ Key string }](kb).Key
	c2, b2 := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	if c2 != 429 || jsonOf[struct{ Error struct{ Code string } }](b2).Error.Code != "plan.concurrency" {
		t.Fatalf("/v1 应 429 plan.concurrency: %d %s", c2, b2)
	}

	once.Do(func() { close(release) })
	select {
	case c := <-done:
		if c != 200 {
			t.Fatalf("第一个生成应成功: %d", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第一个生成没有结束")
	}
	if mp := e.mePlan(t, e.tok); mp.Usage.Concurrent != 0 {
		t.Fatalf("结束后应释放名额: %+v", mp.Usage)
	}
	if code, b := e.send("demo", nil); code != 200 {
		t.Fatalf("释放后应可再次生成: %d %s", code, b)
	}
	// concurrency=0 不限
	e.patchPlan(t, pid, map[string]any{"concurrency": 0})
	if code, b := e.send("demo", nil); code != 200 {
		t.Fatalf("不限并发: %d %s", code, b)
	}
}

// 套餐的模型白名单与每分钟请求数也来自默认套餐
func TestPlanDefaultRPMAndModels(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "m1", ch, nil)
	e.model(t, "m2", ch, nil)
	e.mkPlan(t, map[string]any{"name": "D", "isDefault": true, "allowedModels": []string{"m1"}, "rateLimitRpm": 2})
	if code, b := e.send("m2", nil); code != 403 || errCode([]byte(b)) != "model.not_in_plan" {
		t.Fatalf("默认套餐的模型白名单应生效: %d %s", code, b)
	}
	for i := 0; i < 2; i++ {
		if code, b := e.send("m1", nil); code != 200 {
			t.Fatalf("第 %d 次: %d %s", i, code, b)
		}
	}
	if code, b := e.send("m1", nil); code != 429 || errCode([]byte(b)) != "rate.limited" {
		t.Fatalf("默认套餐的 rpm 应生效: %d %s", code, b)
	}
}
