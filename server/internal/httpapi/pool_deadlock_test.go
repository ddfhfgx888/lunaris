package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// 占着一条数据库连接时再向连接池要第二条，并发达到连接池上限就会互相等待。连接池设为 1 时，这种写法单个请求就会卡住。

func within(t *testing.T, what string, d time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s 超过 %s 没有完成：疑似占着连接又去要第二条", what, d)
	}
}

func TestSinglePoolConnection(t *testing.T) {
	t.Setenv("LUNARIS_DB_MAX_CONNS", "1")
	e, up := newEnv(t)
	ctx := context.Background()

	var admin, user tokenPair
	within(t, "注册", 20*time.Second, func() {
		c, b := e.call("POST", "/api/v1/auth/register", "", map[string]string{"email": "admin@x.com", "password": "password1"})
		if c != 201 {
			t.Errorf("注册管理员: %d %s", c, b)
		}
		admin = jsonOf[tokenPair](b)
		c, b = e.call("POST", "/api/v1/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
		if c != 201 {
			t.Errorf("注册用户: %d %s", c, b)
		}
		user = jsonOf[tokenPair](b)
		if _, err := e.s.createAccount(ctx, "code@x.com", ""); err != nil {
			t.Errorf("createAccount: %v", err)
		}
	})
	claims, err := e.s.Signer.Parse(user.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	uid, org := claims.UserID, claims.OrgID

	within(t, "渠道与模型", 20*time.Second, func() {
		c, b := e.call("POST", "/api/v1/platform/channels", admin.AccessToken, map[string]any{"name": "t", "baseUrl": up, "keys": []string{"sk-test"}})
		if c != 201 {
			t.Errorf("channel: %d %s", c, b)
			return
		}
		ch := jsonOf[struct{ ID string }](b)
		for _, tier := range []string{"free", "plus", "pro"} {
			if c, b = e.call("POST", "/api/v1/platform/models", admin.AccessToken, map[string]any{"slug": "m-" + tier, "channelId": ch.ID, "upstreamName": "up", "minTier": tier}); c != 201 {
				t.Errorf("model: %d %s", c, b)
			}
		}
		e.s.invalidateBilling()
		if c, b = e.call("POST", "/api/v1/platform/channels/"+ch.ID+"/import-models", admin.AccessToken, map[string]any{"models": []map[string]any{{"upstreamName": "gpt-4o-mini"}, {"upstreamName": "claude-x"}}}); c >= 300 {
			t.Errorf("import: %d %s", c, b)
		}
		e.s.invalidateBilling()
		if c, b = e.call("POST", "/api/v1/platform/plans", admin.AccessToken, map[string]any{"name": "Free", "isDefault": true, "quotaAmount": 1}); c >= 300 {
			t.Errorf("plan: %d %s", c, b)
		}
		e.s.invalidateBilling()
		if c, b = e.call("PATCH", "/api/v1/platform/users/"+uid, admin.AccessToken, map[string]any{"creditsDelta": 1000}); c != 204 {
			t.Errorf("adjust: %d %s", c, b)
		}
	})

	within(t, "结算", 10*time.Second, func() {
		e.s.invalidateBilling()
		e.s.settle(ctx, org, uid, "", "m-free", usageCounts{In: 10, Out: 5}, 1234, time.Second, "done")
	})
	var n int
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM usage_records WHERE user_id=$1 AND cost_micro=1234`, uid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("用量记录 %d 条，应为 1（%v）", n, err)
	}

	// 所有不带路径参数的 GET 接口；支付相关的由支付分支修（见审计 P8）
	skip := []string{"/api/v1/platform/payments/channels", "/api/v1/ws"}
	var routes []string
	_ = chi.Walk(e.srv.Config.Handler.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == "GET" && !strings.ContainsAny(route, "{*") && !slices.Contains(skip, route) {
			routes = append(routes, route)
		}
		return nil
	})
	if len(routes) < 100 {
		t.Fatalf("只找到 %d 个接口", len(routes))
	}
	extra := []string{"/api/v1/models?includeLocked=1", "/api/v1/pricing?includeLocked=1", "/api/v1/models?kind=image&includeLocked=1", "/api/v1/platform/revenue/breakdown?groupBy=user"}
	for _, p := range append(routes, extra...) {
		e.s.invalidateBilling()
		rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, _ := http.NewRequestWithContext(rctx, "GET", e.srv.URL+p, nil)
		req.Header.Set("Authorization", "Bearer "+admin.AccessToken)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, err = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		if err != nil {
			t.Errorf("GET %s: %v", p, err)
		}
		cancel()
	}
}

// 很多回复同时结束：全部入账，余额精确，之后数据库仍可用。
func TestConcurrentSettlement(t *testing.T) {
	t.Setenv("LUNARIS_DB_MAX_CONNS", "2")
	e, _ := newEnv(t)
	ctx := context.Background()
	_, b := e.call("POST", "/api/v1/auth/register", "", map[string]string{"email": "admin@x.com", "password": "password1"})
	claims, err := e.s.Signer.Parse(jsonOf[tokenPair](b).AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	const n, cost = 40, 1_000
	const initialBalance = (n + 1) * cost
	e.sql(t, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=EXCLUDED.balance_micro`, claims.UserID, initialBalance)
	within(t, "并发结算", 30*time.Second, func() {
		var wg sync.WaitGroup
		canceled, cancel := context.WithCancel(ctx)
		cancel() // 客户端已经断开的也必须入账
		for i := range n {
			c := ctx
			if i%2 == 0 {
				c = canceled
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.s.invalidateBilling()
				e.s.settle(c, claims.OrgID, claims.UserID, "", fmt.Sprintf("m%d", i), usageCounts{In: 1}, cost, 0, "done")
			}()
		}
		wg.Wait()
	})
	var recs int
	var charged int64
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(charged_micro),0)::bigint FROM usage_records`).Scan(&recs, &charged); err != nil {
		t.Fatal(err)
	}
	if bal := e.s.balanceMicro(ctx, claims.UserID); recs != n || charged != n*cost || bal != initialBalance-n*cost {
		t.Fatalf("记录 %d（应 %d），扣费 %d，余额 %d（应 %d）", recs, n, charged, bal, initialBalance-n*cost)
	}
}

// 图片生成结算途中写库失败：先归还事务的连接再标记失败，连接用完时也不能卡住。
func TestFinishGenerationFailureDoesNotHang(t *testing.T) {
	t.Setenv("LUNARIS_DB_MAX_CONNS", "1")
	e, _ := newEnv(t)
	ctx := context.Background()
	_, b := e.call("POST", "/api/v1/auth/register", "", map[string]string{"email": "admin@x.com", "password": "password1"})
	claims, err := e.s.Signer.Parse(jsonOf[tokenPair](b).AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUNARIS_MEDIA_DIR", t.TempDir())
	var id string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO generations (org_id,user_id,kind,model_slug,prompt,params,status) VALUES ($1,$2,'image','m','p','{}','running') RETURNING id::text`,
		claims.OrgID, claims.UserID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	j := &genJob{ID: id, OrgID: claims.OrgID, UserID: claims.UserID, Kind: mediaKindImage, Model: "m"}
	dup := savedOutput{Idx: 0, File: "a.png", Mime: "image/png"} // 相同序号写两次：第二条违反唯一约束
	within(t, "结算失败处理", 10*time.Second, func() { e.s.finishGeneration(j, &mediaCfg{}, []savedOutput{dup, dup}, upRef{}) })
	var st string
	if err := e.s.DB.QueryRow(ctx, `SELECT status FROM generations WHERE id=$1`, id).Scan(&st); err != nil || st != "failed" {
		t.Fatalf("状态 %q，应为 failed（%v）", st, err)
	}
}
