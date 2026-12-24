package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"
)

// 实时汇率（USD → CNY）：settings.billing.usdRateMode = auto 时，后台每天从公开、免密钥的汇率接口取一次，
// 结果存在 settings.fx_usd_rate。只在“成功且数值在 5 到 9 之间”时生效；否则回退到管理员配置的固定汇率 usdRate。
// 汇率只用于“美元价 → 本币价”的换算（官方价覆盖、上游价格同步、上游实际花费折算），不会让已有的扣费追溯变化；
// 模型单价是存好的本币价，扣费不随汇率实时浮动。

const fxSettingKey = "fx_usd_rate"

// fxSources 按顺序尝试；测试里会替换成假地址。两个接口的响应里都有 rates.CNY。
var fxSources = []struct{ Name, URL string }{
	{"open.er-api.com", "https://open.er-api.com/v6/latest/USD"},
	{"frankfurter", "https://api.frankfurter.app/latest?from=USD&to=CNY"},
}

// fxRefreshEvery：auto 模式下多久取一次。
var fxRefreshEvery = 24 * time.Hour

type fxState struct {
	Rate          float64 `json:"rate"`          // 最近一次成功取到的汇率（失败时保留，仅供展示）
	Source        string  `json:"source"`        // 成功的来源
	FetchedAt     string  `json:"fetchedAt"`     // 最近一次成功的时间
	OK            bool    `json:"ok"`            // 最近一次尝试是否成功
	Error         string  `json:"error"`         // 最近一次失败的原因
	LastAttemptAt string  `json:"lastAttemptAt"` // 最近一次尝试的时间
}

// fxRateOK：人民币兑美元的合理范围，超出视为异常值，不采用。
func fxRateOK(r float64) bool { return !math.IsNaN(r) && r >= 5 && r <= 9 }

func (s *Server) loadFx(ctx context.Context) *fxState { return loadFxOn(ctx, s.DB) }

func loadFxOn(ctx context.Context, q rowQuerier) *fxState {
	var v []byte
	if q.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, fxSettingKey).Scan(&v) != nil {
		return nil
	}
	var st fxState
	if json.Unmarshal(v, &st) != nil {
		return nil
	}
	return &st
}

func (s *Server) saveFx(ctx context.Context, st *fxState) {
	b, _ := json.Marshal(st)
	_, _ = s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, fxSettingKey, b)
	s.invalidateBilling()
}

// parseFxCNY 从 {"rates":{"CNY":7.1}} 里取汇率。
func parseFxCNY(body []byte) (float64, error) {
	var v struct {
		Result string             `json:"result"`
		Rates  map[string]float64 `json:"rates"`
	}
	if json.Unmarshal(body, &v) != nil {
		return 0, errors.New("返回的不是有效的 JSON")
	}
	if v.Result != "" && v.Result != "success" {
		return 0, fmt.Errorf("接口返回 %s", v.Result)
	}
	r, ok := v.Rates["CNY"]
	if !ok || r <= 0 {
		return 0, errors.New("返回里没有 CNY 汇率")
	}
	if !fxRateOK(r) {
		return 0, fmt.Errorf("汇率 %.4f 不在 5 到 9 之间，视为异常值", r)
	}
	return r, nil
}

// refreshFx 立即取一次汇率并保存；全部来源失败时保留上一次成功值（仅展示），生效汇率回退到配置的固定值。
func (s *Server) refreshFx(ctx context.Context) *fxState {
	st := s.loadFx(ctx)
	if st == nil {
		st = &fxState{}
	}
	st.LastAttemptAt = time.Now().UTC().Format(time.RFC3339)
	var errs []string
	for _, src := range fxSources {
		body, err := s.fetchPresetSource(ctx, src.URL) // 走防 SSRF 的出站客户端，15 秒超时
		if err == nil {
			var r float64
			if r, err = parseFxCNY(body); err == nil {
				st.Rate, st.Source, st.FetchedAt, st.OK, st.Error = round6(r), src.Name, st.LastAttemptAt, true, ""
				s.saveFx(ctx, st)
				return st
			}
		}
		errs = append(errs, src.Name+"："+err.Error())
	}
	st.OK, st.Error = false, trunc(fmt.Sprint(errs), 300)
	s.saveFx(ctx, st)
	return st
}

// runFxIfDue：auto 模式且距上次尝试已满 fxRefreshEvery 时取一次（随 10 分钟的上游同步 ticker 检查）。
func (s *Server) runFxIfDue(ctx context.Context) bool {
	cfg := s.billingCfg(ctx)
	if cfg.UsdRateMode != usdRateAuto || cfg.Currency != "CNY" {
		return false
	}
	if st := s.loadFx(ctx); st != nil && st.LastAttemptAt != "" {
		if t, err := time.Parse(time.RFC3339, st.LastAttemptAt); err == nil && time.Since(t) < fxRefreshEvery {
			return false
		}
	}
	s.refreshFx(ctx)
	return true
}

func (s *Server) fxJSON(ctx context.Context) map[string]any {
	cfg := s.billingCfg(ctx)
	out := map[string]any{"mode": cfg.UsdRateMode, "fixedRate": cfg.UsdRateFixed, "effectiveRate": cfg.UsdRate, "currency": cfg.Currency,
		"effectiveSource": "fixed", "rate": nil, "source": nil, "fetchedAt": nil, "ok": nil, "error": nil, "lastAttemptAt": nil}
	if cfg.UsdRateMode == usdRateAuto && cfg.UsdRate != cfg.UsdRateFixed {
		out["effectiveSource"] = "auto"
	}
	if st := s.loadFx(ctx); st != nil {
		out["rate"], out["source"], out["fetchedAt"], out["ok"], out["error"], out["lastAttemptAt"] = nz0(st.Rate), st.Source, st.FetchedAt, st.OK, st.Error, st.LastAttemptAt
		if cfg.UsdRateMode == usdRateAuto && st.OK && fxRateOK(st.Rate) && cfg.Currency == "CNY" {
			out["effectiveSource"] = "auto"
		}
	}
	return out
}

func nz0(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}

// getFx：GET /platform/billing/fx —— 当前生效汇率、模式、固定值、最近一次实时取值的来源与时间。
func (s *Server) getFx(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.fxJSON(r.Context()))
}

// postFxRefresh：POST /platform/billing/fx/refresh —— 立即取一次实时汇率（fixed 模式下也可取，用于预览，但不生效）。
func (s *Server) postFxRefresh(w http.ResponseWriter, r *http.Request) {
	st := s.refreshFx(r.Context())
	s.audit(r, "billing.fx_refresh", "setting", fxSettingKey, map[string]any{"ok": st.OK, "rate": st.Rate, "source": st.Source, "error": st.Error})
	writeJSON(w, http.StatusOK, s.fxJSON(r.Context()))
}
