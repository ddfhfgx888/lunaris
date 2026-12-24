package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// 按套餐覆盖的默认模型：存在 settings 表（键 plan_defaults:<套餐 id>），形如 {"title": "slug", ...}。
// 解析顺序：用户偏好 → 套餐覆盖 → 平台默认 → 第一个可用模型（见 resolveDefaultModel）。

func planDefaultsKey(planID string) string { return "plan_defaults:" + planID }

func (s *Server) planDefaults(ctx context.Context, planID string) map[string]string {
	out := map[string]string{}
	if planID == "" {
		return out
	}
	var v json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, planDefaultsKey(planID)).Scan(&v) == nil {
		_ = json.Unmarshal(v, &out)
	}
	return out
}

// GET /platform/plans/{id}/default-models
func (s *Server) getPlanDefaults(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var ok bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM plans WHERE id::text=$1)`, id).Scan(&ok)
	if !ok {
		writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
		return
	}
	writeJSON(w, http.StatusOK, s.planDefaults(r.Context(), id))
}

// PUT /platform/plans/{id}/default-models：整体替换，空对象 = 清除覆盖。键与校验同 PUT /platform/settings/defaults。
func (s *Server) putPlanDefaults(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var ok bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM plans WHERE id::text=$1)`, id).Scan(&ok)
	if !ok {
		writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
		return
	}
	var v json.RawMessage
	if !decode(w, r, &v) {
		return
	}
	norm, msg := s.validateDefaults(r.Context(), v)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
		return
	}
	if string(norm) == "{}" || len(norm) == 0 {
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM settings WHERE key=$1`, planDefaultsKey(id))
	} else {
		_, _ = s.DB.Exec(r.Context(), `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, planDefaultsKey(id), []byte(norm))
	}
	s.audit(r, "plan.defaults", "plan", id, norm)
	w.WriteHeader(http.StatusNoContent)
}
