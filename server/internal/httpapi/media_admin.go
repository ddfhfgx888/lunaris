package httpapi

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// 平台管理员的生成记录：全站列表、按天按模型的统计、删除。

func (s *Server) mediaPlatformRoutes(r chi.Router) {
	r.Get("/generations", s.platformListGenerations)
	r.Get("/generations/stats", s.platformGenerationStats)
	r.Delete("/generations/{id}", s.platformDeleteGeneration)
}

func (s *Server) platformListGenerations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, status, userID, model := q.Get("kind"), q.Get("status"), q.Get("userId"), q.Get("model")
	if (kind != "" && kind != mediaKindImage && kind != mediaKindVideo) || (status != "" && !slices.Contains(genStatuses, status)) || (userID != "" && !uuidRe.MatchString(userID)) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind、status 或 userId 的取值无效")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var args []any
	var where []string
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if kind != "" {
		add(`g.kind=?`, kind)
	}
	if status != "" {
		add(`g.status=?`, status)
	}
	if userID != "" {
		add(`g.user_id=?::uuid`, userID)
	}
	if model != "" {
		add(`g.model_slug=?`, model)
	}
	if cur := q.Get("cursor"); cur != "" {
		t, id, ok := decodeCursor(cur)
		if !ok {
			writeErr(w, http.StatusBadRequest, "request.invalid", "cursor 无效")
			return
		}
		args = append(args, t, id)
		where = append(where, fmt.Sprintf(`(g.created_at, g.id) < ($%d, $%d::uuid)`, len(args)-1, len(args)))
	}
	args = append(args, limit+1)
	sql := `SELECT ` + genCols + `, u.email FROM generations g JOIN users u ON u.id=g.user_id`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, " AND ")
	}
	sql += fmt.Sprintf(` ORDER BY g.created_at DESC, g.id DESC LIMIT $%d`, len(args))
	rows, err := s.DB.Query(r.Context(), sql, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type item struct {
		g     *genRow
		email string
	}
	var items []item
	for rows.Next() {
		var email string
		if g, err := scanGen(rows, &email); err == nil {
			items = append(items, item{g, email})
		}
	}
	rows.Close()
	next := any(nil)
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1].g
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.g.ID)
	}
	outs := s.loadOutputs(r.Context(), ids)
	data := make([]map[string]any, 0, len(items))
	for _, it := range items {
		j := it.g.json(outs[it.g.ID])
		j["userId"], j["userEmail"], j["orgId"] = it.g.UserID, it.email, it.g.OrgID
		j["upstreamTaskId"] = it.g.TaskID
		var dur any
		if it.g.StartedAt != nil && it.g.FinishedAt != nil {
			dur = it.g.FinishedAt.Sub(*it.g.StartedAt).Seconds()
		}
		j["durationSec"] = dur
		data = append(data, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "nextCursor": next})
}

// platformGenerationStats：按天按模型的次数 / 成功率 / 花费（UTC 日期）。
func (s *Server) platformGenerationStats(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 7
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT to_char(g.created_at AT TIME ZONE 'UTC','YYYY-MM-DD'), g.model_slug, g.kind, count(*),
		        count(*) FILTER (WHERE g.status='succeeded'), count(*) FILTER (WHERE g.status='failed'), count(*) FILTER (WHERE g.status='canceled'),
		        COALESCE(sum(g.credits),0), COALESCE(sum(g.cost_micro),0), COALESCE(avg(EXTRACT(EPOCH FROM (g.finished_at-g.started_at))) FILTER (WHERE g.status='succeeded'),0)::float8
		 FROM generations g WHERE g.created_at >= `+todayStartSQL+` - ($1::int - 1) * interval '1 day'
		 GROUP BY 1,2,3 ORDER BY 1 DESC, 2`, days)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	data := []map[string]any{}
	var tTotal, tOK, tFail, tCancel int
	var tCredits, tCost int64
	for rows.Next() {
		var day, model, kind string
		var total, ok, fail, cancel int
		var credits, costM int64
		var avg float64
		if rows.Scan(&day, &model, &kind, &total, &ok, &fail, &cancel, &credits, &costM, &avg) != nil {
			continue
		}
		rate := 0.0
		if done := ok + fail; done > 0 {
			rate = float64(ok) / float64(done)
		}
		data = append(data, map[string]any{"date": day, "model": model, "kind": kind, "total": total, "succeeded": ok, "failed": fail, "canceled": cancel,
			"successRate": rate, "credits": credits, "costAmount": amtOf(costM), "avgSeconds": avg})
		tTotal, tOK, tFail, tCancel, tCredits = tTotal+total, tOK+ok, tFail+fail, tCancel+cancel, tCredits+credits
		tCost += costM
	}
	rate := 0.0
	if done := tOK + tFail; done > 0 {
		rate = float64(tOK) / float64(done)
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": days, "data": data,
		"totals": map[string]any{"total": tTotal, "succeeded": tOK, "failed": tFail, "canceled": tCancel, "successRate": rate, "credits": tCredits, "costAmount": amtOf(tCost)}, "currency": s.currencyOf(r.Context())})
}

func (s *Server) platformDeleteGeneration(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) || !s.removeGeneration(r.Context(), id, "") {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	s.audit(r, "generation.delete", "generation", id, map[string]any{"by": "admin"})
	w.WriteHeader(http.StatusNoContent)
}
