package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

const operatorKey = "operator.v1"

type operatorPolicy struct {
	Enabled  bool            `json:"enabled"`
	Grants   map[string]bool `json:"grants"`
	Brief    string          `json:"brief"`
	Limit    int             `json:"limit"`
	Gift     float64         `json:"gift"`
	Discount int             `json:"discount"`
	Hours    int             `json:"hours"`
	Markup   int             `json:"markup"`
	Change   int             `json:"change"`
}

func (p operatorPolicy) valid() bool {
	if len(p.Brief) > 4000 || p.Limit < 1 || p.Limit > 100 || p.Gift < 0.01 || p.Gift > 1000 || p.Discount < 1 || p.Discount > 90 || p.Hours < 1 || p.Hours > 168 || p.Markup < 0 || p.Markup > 500 || p.Change < 1 || p.Change > 50 {
		return false
	}
	for k := range p.Grants {
		switch k {
		case "library", "approve", "restrict", "credits", "reset", "plan", "price", "sale":
		default:
			return false
		}
	}
	return true
}

type opChoice struct {
	Kind      string  `json:"kind"`
	Target    string  `json:"target"`
	Before    float64 `json:"before,omitempty"`
	After     float64 `json:"after,omitempty"`
	Output    float64 `json:"output,omitempty"`
	NewOutput float64 `json:"newOutput,omitempty"`
	Verified  bool    `json:"verified,omitempty"`
	Flags     int     `json:"flags,omitempty"`
	Uses      int     `json:"uses,omitempty"`
	Label     string  `json:"label,omitempty"`
}
type opReport struct {
	Library    int        `json:"library,omitempty"`
	Prices     int        `json:"prices,omitempty"`
	Sources    []string   `json:"sources,omitempty"`
	Problems   []string   `json:"problems,omitempty"`
	Choices    []opChoice `json:"choices,omitempty"`
	Candidates int        `json:"candidates"`
}

func operatorReady() bool {
	model := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_MODEL"))
	if model == "" {
		return false
	}
	rawURL := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_URL"))
	if strings.HasPrefix(rawURL, "internal://") {
		return true
	}
	u, err := url.Parse(rawURL)
	return err == nil && u.Host != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))
}
func (s *Server) operatorPanel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := operatorPolicy{Grants: map[string]bool{}, Limit: 10, Gift: 1, Discount: 10, Hours: 24, Markup: 20, Change: 10}
	switch r.Method {
	case "PUT":
		if !decode(w, r, &p) {
			return
		}
		if !p.valid() || p.Grants == nil {
			writeErr(w, 400, "request.invalid", "参数无效")
			return
		}
		if s.saveSetting(ctx, operatorKey, p) != nil {
			writeErr(w, 500, "internal", "服务器错误")
			return
		}
		s.audit(r, "operator.policy", "setting", operatorKey, p)
	case "DELETE":
		var undo struct {
			Run    int64
			Target string
		}
		if !decode(w, r, &undo) {
			return
		}
		tag, err := s.DB.Exec(ctx, "UPDATE operator_actions SET expires=now() WHERE run_id=$1 AND target=$2 AND expires>now() AND kind IN ('restrict','sale')", undo.Run, undo.Target)
		if err != nil || tag.RowsAffected() != 1 {
			writeErr(w, 409, "request.invalid", "参数无效")
			return
		}
		s.audit(r, "operator.stop", "operator", undo.Target, undo)
		s.loadSetting(ctx, operatorKey, &p)
	case "POST":
		var arg struct {
			Preview bool `json:"preview"`
		}
		if !decode(w, r, &arg) {
			return
		}
		id := s.runOperator(ctx, true, arg.Preview)
		if id == 0 {
			writeErr(w, 409, "operator.busy", "请先保存并启用次属运营，或等待上一轮结束")
			return
		}
		s.audit(r, "operator.run", "setting", operatorKey, map[string]any{"run": id, "preview": arg.Preview})
	default:
		s.loadSetting(ctx, operatorKey, &p)
	}
	if r.Method == "POST" {
		s.loadSetting(ctx, operatorKey, &p)
	}
	rows, err := s.DB.Query(ctx, `SELECT json_build_object('id',id,'started',started,'finished',finished,'preview',preview,'report',report,'active',(SELECT json_object_agg(target,expires) FROM operator_actions a WHERE a.run_id=operator_runs.id AND a.expires>now())) FROM operator_runs ORDER BY id DESC LIMIT 20`)
	if err != nil {
		writeErr(w, 500, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	runs := []json.RawMessage{}
	for rows.Next() {
		var b json.RawMessage
		if rows.Scan(&b) == nil {
			runs = append(runs, b)
		}
	}
	writeJSON(w, 200, map[string]any{"policy": p, "runs": runs, "ready": operatorReady(), "model": os.Getenv("LUNARIS_OPS_AI_MODEL"), "currency": s.billingCfg(ctx).Currency})
}

// Claim the daily slot across replicas, including manual execution. A preview never consumes it.
func (s *Server) runOperator(ctx context.Context, manual, preview bool) int64 {
	var p operatorPolicy
	if !s.loadSetting(ctx, operatorKey, &p) && preview {
		p = operatorPolicy{Grants: map[string]bool{}, Limit: 10, Gift: 1, Discount: 10, Hours: 24, Markup: 20, Change: 10}
	}
	if !p.valid() || (!preview && !p.Enabled) {
		return 0
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('operator.v1'))"); err != nil {
		return 0
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO operator_runs(preview) SELECT $1::boolean WHERE NOT EXISTS(
 SELECT 1 FROM operator_runs WHERE (finished IS NULL AND started>now()-interval '5 min') OR
 (NOT $2 AND NOT preview AND started>now()-interval '24 hours')) RETURNING id`, preview, manual).Scan(&id)
	if err != nil || tx.Commit(ctx) != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	var out opReport
	defer func() {
		end, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if ctx.Err() != nil {
			out.Problems = append(out.Problems, "timeout")
		}
		_, _ = s.DB.Exec(end, "UPDATE operator_runs SET finished=now(),report=$2 WHERE id=$1", id, out)
	}()
	table := s.ensurePriceTable(ctx)
	if p.Grants["library"] && !preview {
		ov, sources := s.updatePresetLibrary(ctx)
		if ov == nil {
			out.Problems = append(out.Problems, "library")
		} else {
			out.Library = ov.Updated
		}
		for _, source := range sources {
			if source.OK {
				out.Sources = append(out.Sources, source.Name)
			} else {
				out.Problems = append(out.Problems, source.Name)
			}
		}
		table, err = s.refreshPriceTable(ctx)
		if err != nil {
			out.Problems = append(out.Problems, "prices")
			table = nil
		} else {
			out.Prices = len(table.Prices)
		}
	}
	if len(p.Grants) == 1 && p.Grants["library"] {
		return id
	}
	if !operatorReady() {
		out.Problems = append(out.Problems, "offline")
		return id
	}
	bill := s.billingCfg(ctx)
	choices, err := s.operatorChoices(ctx, p, table, bill)
	if err != nil {
		out.Problems = append(out.Problems, "data")
		return id
	}
	out.Candidates = len(choices)
	if len(choices) == 0 {
		return id
	}
	picks, err := s.operatorDecide(ctx, p, choices)
	if err != nil {
		out.Problems = append(out.Problems, "ai")
		return id
	}
	seen := map[string]bool{}
	for _, i := range picks {
		if i < 0 || i >= len(choices) || len(out.Choices) >= p.Limit {
			continue
		}
		c := choices[i]
		if seen[c.Target] {
			continue
		}
		seen[c.Target] = true
		if !preview && !s.applyOperator(ctx, id, p, c, bill) {
			out.Problems = append(out.Problems, "skipped")
			continue
		}
		out.Choices = append(out.Choices, c)
	}
	return id
}

const operatorSystemPrompt = `You operate a subscription platform. Return only JSON {"select":[0,2]} with zero-based Index values, at most policy.limit, one per Entity. Abstain if uncertain. approve=pending signup, restrict=temporary chat/payment block for repeat risk flags in 24h, credits/reset=welcome cards for verified new users, uses=24h requests, price=model rates per million, plan=personal SKU price in cents, sale=limited discount. Follow the administrator brief. No flags or uses means zero. Missing verified means false.`

// extractOperatorJSON 兼容模型用 ```json ... ``` 代码块包裹 JSON 的情况，提取最外层 JSON 对象。
func extractOperatorJSON(raw string) []byte {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			s = s[idx+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	if a, b := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}'); a >= 0 && b > a {
		return []byte(s[a : b+1])
	}
	return []byte(s)
}

// Only indexes cross the trust boundary. No account IDs, email, messages, or SQL reach the model.
func (s *Server) operatorDecide(ctx context.Context, p operatorPolicy, choices []opChoice) ([]int, error) {
	data := append([]opChoice(nil), choices...)
	ids := map[string]int{}
	for i, c := range data {
		if _, ok := ids[c.Target]; !ok {
			ids[c.Target] = len(ids) + 1
		}
		data[i].Target = ""
		data[i].Label = ""
	}
	type input struct {
		Index, Entity int
		Action        opChoice
	}
	options := make([]input, len(data))
	for i, c := range data {
		options[i] = input{i, ids[choices[i].Target], c}
	}
	payload, _ := json.Marshal(map[string]any{"policy": p, "options": options})
	rawURL := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_URL"))
	model := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_MODEL"))

	var content string
	if strings.HasPrefix(rawURL, "internal://") {
		cands, err := s.routeCandsFor(ctx, model, "", "")
		if err != nil || len(cands) == 0 {
			return nil, errors.New("no operator model route")
		}
		cands = orderRoutes(cands, routeBreaker, rand.Float64)
		// 对临时 429 限流做一次短退避重试，提升 Vertex AI 等上游稳定性
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				select {
				case <-time.After(3 * time.Second):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			outCh := make(chan gateway.Event, 32)
			var buf strings.Builder
			var streamErr error
			go s.streamRouted(callCtx, cands, func(c routeCand, apiKey string) gateway.Request {
				return gateway.Request{
					BaseURL:   c.BaseURL,
					APIKey:    apiKey,
					Model:     c.Upstream,
					MaxTokens: 1024,
					Messages: []gateway.Message{
						{Role: "system", Content: operatorSystemPrompt},
						{Role: "user", Content: string(payload)},
					},
				}
			}, outCh)
			for ev := range outCh {
				if ev.Text != "" {
					buf.WriteString(ev.Text)
				}
				if ev.Err != nil {
					streamErr = ev.Err
				}
			}
			cancel()
			if streamErr == nil && strings.TrimSpace(buf.String()) != "" {
				content = buf.String()
				lastErr = nil
				break
			}
			lastErr = streamErr
			if !gateway.IsRetryable(streamErr) {
				break
			}
		}
		if lastErr != nil || strings.TrimSpace(content) == "" {
			return nil, errors.New("operator model failed")
		}
	} else {
		body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{
			{"role": "system", "content": operatorSystemPrompt},
			{"role": "user", "content": string(payload)}}})
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(callCtx, "POST", rawURL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if key := os.Getenv("LUNARIS_OPS_AI_KEY"); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := cl.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var answer struct {
			Choices []struct{ Message struct{ Content string } }
		}
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil || len(answer.Choices) == 0 {
			return nil, errors.New("invalid decision")
		}
		content = answer.Choices[0].Message.Content
	}
	var selection struct{ Select []int }
	if json.Unmarshal(extractOperatorJSON(content), &selection) != nil || selection.Select == nil {
		return nil, errors.New("invalid decision")
	}
	return selection.Select, nil
}

func (s *Server) operatorChoices(ctx context.Context, p operatorPolicy, t *priceTable, b billingCfg) ([]opChoice, error) {
	var all []opChoice
	add := func(c opChoice) {
		if p.Grants[c.Kind] {
			all = append(all, c)
		}
	}
	if p.Grants["approve"] || p.Grants["restrict"] || p.Grants["credits"] || p.Grants["reset"] {
		rows, err := s.DB.Query(ctx, `WITH flags AS (SELECT actor_id,count(*) n FROM audit_logs WHERE action='risk.trigger' AND created_at>now()-interval '1 day' GROUP BY actor_id)
 SELECT u.id::text,status,email_verified_at IS NOT NULL,coalesce(f.n,0),
 (SELECT count(*) FROM usage_records WHERE user_id=u.id AND created_at>now()-interval '1 day')
 FROM users u LEFT JOIN flags f ON f.actor_id=u.id WHERE platform_role='' AND
 ((status='pending' AND $1) OR (status='active' AND ((f.n>=3 AND $2) OR
 ($3 AND coalesce(f.n,0)=0 AND email_verified_at IS NOT NULL AND created_at>now()-interval '7 days'
 AND NOT EXISTS(SELECT 1 FROM operator_actions WHERE target=u.id::text AND kind IN ('credits','reset'))))))
 ORDER BY f.n DESC NULLS LAST,status DESC,u.created_at LIMIT 60`, p.Grants["approve"], p.Grants["restrict"], p.Grants["credits"] || p.Grants["reset"])
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c opChoice
			var status string
			if err = rows.Scan(&c.Target, &status, &c.Verified, &c.Flags, &c.Uses); err != nil {
				rows.Close()
				return nil, err
			}
			switch {
			case status == "pending":
				if c.Flags == 0 {
					c.Kind = "approve"
					add(c)
				}
			case c.Flags >= 3:
				c.Kind = "restrict"
				c.After = float64(p.Hours)
				add(c)
			default:
				c.Kind = "reset"
				add(c)
				c.Kind = "credits"
				c.After = p.Gift
				add(c)
			}
		}
		rows.Close()
		if rows.Err() != nil {
			return nil, rows.Err()
		}
	}
	if p.Grants["sale"] || p.Grants["plan"] {
		rows, err := s.DB.Query(ctx, `SELECT i.id::text,i.name,i.price_cents,coalesce(i.first_price_cents,0),coalesce(i.list_price_cents,0)
 FROM price_items i JOIN plans p ON p.id=i.plan_id WHERE i.enabled AND NOT i.is_sample AND i.kind='plan_subscription' AND p.audience='personal' AND i.price_cents>1
 AND NOT EXISTS(SELECT 1 FROM operator_actions WHERE target=i.id::text AND (expires>now() OR created>now()-interval '7 days')) ORDER BY i.sort,i.id LIMIT 40`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c opChoice
			var first, list float64
			if err = rows.Scan(&c.Target, &c.Label, &c.Before, &first, &list); err != nil {
				rows.Close()
				return nil, err
			}
			c.Kind = "sale"
			c.After = math.Floor(c.Before * float64(100-p.Discount) / 100)
			if c.After > 0 {
				add(c)
			}
			c.Kind = "plan"
			for _, sign := range []int{-1, 1} {
				c.After = c.Before + float64(sign)*math.Floor(c.Before*float64(p.Change)/100)
				if c.After > first && c.After != c.Before && (list == 0 || c.After <= list) {
					add(c)
				}
			}
		}
		rows.Close()
		if rows.Err() != nil {
			return nil, rows.Err()
		}
	}
	if p.Grants["price"] && t != nil {
		rows, err := s.DB.Query(ctx, `SELECT id::text,slug,price_input_per_m::float8,price_output_per_m::float8 FROM models m WHERE price_per_call=0 AND price_input_per_m>0 AND price_output_per_m>0 AND NOT EXISTS(SELECT 1 FROM operator_actions WHERE target=m.id::text AND created>now()-interval '1 day') ORDER BY slug`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var c opChoice
			if err = rows.Scan(&c.Target, &c.Label, &c.Before, &c.Output); err != nil {
				return nil, err
			}
			rate, ok := t.Prices[c.Label]
			if !ok || rate.In <= 0 || rate.Out <= 0 {
				continue
			}
			c.Kind = "price"
			mul := b.UsdRate * (1 + float64(p.Markup)/100)
			c.After = round6(rate.In * mul)
			c.NewOutput = round6(rate.Out * mul)
			if (c.Before != c.After || c.Output != c.NewOutput) && math.Max(math.Abs(c.After/c.Before-1), math.Abs(c.NewOutput/c.Output-1)) <= float64(p.Change)/100+1e-9 {
				add(c)
			}
			if len(all) >= 260 {
				break
			}
		}
		if rows.Err() != nil {
			return nil, rows.Err()
		}
	}
	return all, nil
}

func (s *Server) applyOperator(ctx context.Context, id int64, p operatorPolicy, c opChoice, b billingCfg) bool {
	if !p.Enabled || !p.Grants[c.Kind] || !p.valid() {
		return false
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var n int
	if tx.QueryRow(ctx, "SELECT 1 FROM settings WHERE key=$1 AND value=$2::jsonb FOR UPDATE", operatorKey, p).Scan(&n) != nil {
		return false
	}
	if tx.QueryRow(ctx, `SELECT count(*) FROM operator_actions WHERE created>now()-interval '1 day'`).Scan(&n) != nil || n >= p.Limit {
		return false
	}
	if tx.QueryRow(ctx, `SELECT count(*) FROM operator_actions WHERE target=$1 AND (created>now()-interval '1 day' OR expires>now() OR ($2 IN ('reset','credits') AND kind IN ('reset','credits')) OR ($2 IN ('sale','plan') AND created>now()-interval '7 days'))`, c.Target, c.Kind).Scan(&n) != nil || n != 0 {
		return false
	}
	one := func(q string, args ...any) bool {
		tag, e := tx.Exec(ctx, q, args...)
		return e == nil && tag.RowsAffected() == 1
	}
	var expires *time.Time
	discount := 0
	switch c.Kind {
	case "approve":
		if !one(`UPDATE users SET status='active' WHERE id=$1 AND platform_role='' AND status='pending' AND (email_verified_at IS NOT NULL)=$2 AND NOT EXISTS (SELECT 1 FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger' AND created_at>now()-interval '1 day')`, c.Target, c.Verified) {
			return false
		}
	case "restrict":
		if !one(`SELECT 1 FROM users WHERE id=$1 AND platform_role='' AND status='active' AND (SELECT count(*) FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger' AND created_at>now()-interval '1 day')>=3 FOR UPDATE`, c.Target) {
			return false
		}
	case "credits", "reset":
		if !one(`SELECT 1 FROM users WHERE id=$1 AND platform_role='' AND status='active' AND email_verified_at IS NOT NULL AND created_at>now()-interval '7 days' AND NOT EXISTS(SELECT 1 FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger' AND created_at>now()-interval '1 day') FOR UPDATE`, c.Target) {
			return false
		}
		amount := int64(0)
		if c.Kind == "credits" {
			amount = microOf(p.Gift)
		}
		code := genCode("LU")
		if !one(`WITH batch AS (INSERT INTO redeem_batches(name,type,credits,amount_micro,max_uses,expires_at,reset_max_per_7d) VALUES ('Lunaris Operator',$1,$2,$3,1,now()+interval '7 days',1) RETURNING id)
 INSERT INTO redeem_codes(batch_id,code_hash,code_prefix,recipient,delivery) SELECT id,$4,$5,$6,$7 FROM batch`, c.Kind, b.credits(amount), amount, hashCode(code), code[:8], c.Target, s.seal(code)) {
			return false
		}
	case "sale", "plan":
		if !one(`SELECT 1 FROM price_items i JOIN plans p ON p.id=i.plan_id WHERE i.id=$1 AND i.enabled AND NOT i.is_sample AND i.kind='plan_subscription' AND p.audience='personal' AND i.price_cents=$2 FOR UPDATE OF i`, c.Target, int64(c.Before)) {
			return false
		}
		if c.Kind == "sale" {
			discount = p.Discount
		} else if !one(`UPDATE price_items SET price_cents=$2,updated_at=now() WHERE id=$1 AND coalesce(first_price_cents,0)<$2 AND (list_price_cents IS NULL OR list_price_cents>=$2)`, c.Target, int64(c.After)) {
			return false
		}
	case "price":
		if !one(`UPDATE models SET price_input_per_m=$2,price_output_per_m=$3 WHERE id=$1 AND price_input_per_m=$4 AND price_output_per_m=$5 AND price_per_call=0 AND slug=$6`, c.Target, c.After, c.NewOutput, c.Before, c.Output, c.Label) {
			return false
		}
	default:
		return false
	}
	if c.Kind == "restrict" || c.Kind == "sale" {
		end := time.Now().Add(time.Duration(p.Hours) * time.Hour)
		expires = &end
	}
	if !one("INSERT INTO operator_actions(run_id,kind,target,detail,discount,expires) VALUES ($1,$2,$3,$4,$5,$6)", id, c.Kind, c.Target, c, discount, expires) {
		return false
	}
	if !one("INSERT INTO audit_logs(action,target_type,target_id,detail) VALUES ($1,'operator',$2,$3)", "operator."+c.Kind, c.Target, c) {
		return false
	}
	if tx.Commit(ctx) != nil {
		return false
	}
	if c.Kind == "approve" {
		s.accountNotice(ctx, c.Target, "status.active")
	}
	return true
}

func (s *Server) operatorGifts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT c.delivery,b.type,b.amount_micro,b.expires_at FROM redeem_codes c JOIN redeem_batches b ON b.id=c.batch_id WHERE recipient=$1 AND NOT c.disabled AND c.used_count=0 AND b.expires_at>now()`, claimsOf(r).UserID)
	if err != nil {
		writeErr(w, 500, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	gifts := []map[string]any{}
	for rows.Next() {
		var enc, kind string
		var amount int64
		var end time.Time
		if rows.Scan(&enc, &kind, &amount, &end) == nil {
			if code, ok := s.unseal(enc); ok {
				gifts = append(gifts, map[string]any{"code": code, "kind": kind, "amount": amtOf(amount), "expires": end})
			}
		}
	}
	writeJSON(w, 200, map[string]any{"gifts": gifts})
}

func salePrice(ctx context.Context, q pgxQuerier, x *priceItem, pay int64) (int64, *time.Time) {
	if x.Kind != kindPlanSub {
		return pay, nil
	}
	var end time.Time
	var d int64
	if q.QueryRow(ctx, `SELECT discount,expires FROM operator_actions WHERE kind='sale' AND target=$1 AND expires>now() AND (detail->>'before')::numeric=$2 ORDER BY created DESC LIMIT 1`, x.ID, x.PriceCents).Scan(&d, &end) == nil {
		offer := x.PriceCents * (100 - d) / 100
		if offer > 0 && offer < pay {
			return offer, &end
		}
	}
	return pay, nil
}
