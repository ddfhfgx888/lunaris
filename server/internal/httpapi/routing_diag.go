package httpapi

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// 路由排查（管理员调试用）：
//   - GET /platform/diagnostics/routing?model=&userId=&purpose=&orgId=：该模型对该用户在该用途下的候选路由顺序（同 route-groups/resolve），
//     另附用途设置、模型默认线路、各路由的用途分布、分流规则是否已应用到该模型、该用户最近的用量记录里实际判定的用途与渠道；
//   - GET /platform/routing/rules 新增 purposeStatus：每个对话模型当前路由的用途分布，部署后核对“分流规则是否已应用”。

// purposeDist 统计一组路由的用途分布：chat / code / auxiliary 为明确列出该用途的启用路由数，all 为“全部用途”（purposes 为空）的启用路由数。
type routeRow struct {
	Channel  string   `json:"channelName"`
	Upstream string   `json:"upstream"`
	Purposes []string `json:"purposes"`
	Managed  string   `json:"managed,omitempty"`
	Priority int      `json:"priority"`
	Enabled  bool     `json:"enabled"`
}

func purposeDist(rows []routeRow) map[string]int {
	d := map[string]int{"chat": 0, "code": 0, "auxiliary": 0, "all": 0}
	for _, r := range rows {
		if !r.Enabled {
			continue
		}
		if len(r.Purposes) == 0 {
			d["all"]++
		}
		for _, p := range r.Purposes {
			d[p]++
		}
	}
	return d
}

// modelRouteRows 读取对话模型的全部路由（含停用的），按模型分组。slug 非空时只取该模型。
func (s *Server) modelRouteRows(ctx context.Context, slug string) (map[string][]routeRow, []string) {
	rows, err := s.DB.Query(ctx,
		`SELECT m.slug, c.name, r.upstream_name, r.purposes, r.managed, r.priority, r.enabled AND c.status='active'
		 FROM model_routes r JOIN models m ON m.id=r.model_id JOIN channels c ON c.id=r.channel_id
		 WHERE m.enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`) AND ($1='' OR m.slug=$1)
		 ORDER BY m.slug, r.priority DESC, c.name`, slug)
	out := map[string][]routeRow{}
	var order []string
	if err != nil {
		return out, order
	}
	defer rows.Close()
	for rows.Next() {
		var sl string
		var r routeRow
		if rows.Scan(&sl, &r.Channel, &r.Upstream, &r.Purposes, &r.Managed, &r.Priority, &r.Enabled) != nil {
			continue
		}
		if r.Purposes == nil {
			r.Purposes = []string{}
		}
		if _, ok := out[sl]; !ok {
			order = append(order, sl)
		}
		out[sl] = append(out[sl], r)
	}
	return out, order
}

// purposeStatus：每个对话模型的路由用途分布与是否有分流管理的路由（rulesApplied）。
// splitReady = 同时存在服务 chat 与服务 code 的不同路由（否则所有用途都落在同一批路由上，分流不起作用）。
func (s *Server) purposeStatus(ctx context.Context) map[string]any {
	byModel, order := s.modelRouteRows(ctx, "")
	models := []map[string]any{}
	applied, ready := 0, 0
	for _, sl := range order {
		rs := byModel[sl]
		d := purposeDist(rs)
		managed := slices.ContainsFunc(rs, func(r routeRow) bool { return r.Managed != "" })
		split := d["chat"] > 0 && d["code"] > 0
		if managed {
			applied++
		}
		if split {
			ready++
		}
		models = append(models, map[string]any{"model": sl, "routes": rs, "distribution": d, "rulesApplied": managed, "splitReady": split})
	}
	return map[string]any{"models": models, "total": len(order), "rulesApplied": applied, "splitReady": ready}
}

// GET /platform/diagnostics/routing
func (s *Server) diagnoseRouting(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	uid, model, purpose := q.Get("userId"), q.Get("model"), q.Get("purpose")
	if uid == "" {
		uid = claimsOf(r).UserID
	}
	if purpose == "" {
		purpose = purposeChat
	}
	res, f := s.routeResolveInfo(ctx, uid, model, q.Get("orgId"), purpose)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	cfg := s.routingPurposeConfig(ctx)
	res["purposeConfig"] = cfg
	byModel, _ := s.modelRouteRows(ctx, model)
	rs := byModel[model]
	if rs == nil {
		rs = []routeRow{}
	}
	d := purposeDist(rs)
	res["routes"], res["distribution"] = rs, d
	res["rulesApplied"] = slices.ContainsFunc(rs, func(r routeRow) bool { return r.Managed != "" })
	res["splitReady"] = d["chat"] > 0 && d["code"] > 0
	// 模型默认线路：选中时辅助调用与没选过线路的用户只在线路内选，用途不参与
	if lc, _ := s.chooseLine(ctx, lineReq{Slug: model, UserID: res["userId"].(string), OrgID: res["orgId"].(string)}); lc.ID != "" {
		res["defaultLine"] = map[string]any{"id": lc.ID, "label": lc.Label, "source": lc.Source}
	} else {
		res["defaultLine"] = nil
	}
	var hints []string
	switch {
	case !cfg.Enabled:
		hints = append(hints, "用途分流已关闭（routing_purpose.enabled=false），所有请求按优先级 / 权重选路由")
	case !res["splitReady"].(bool):
		hints = append(hints, "该模型没有同时服务 chat 与 code 的不同路由：分流规则未应用或未覆盖该模型，日常对话与长程任务走同一批路由")
	}
	if fb, _ := res["purposeFallback"].(string); fb != "" {
		hints = append(hints, "没有服务 "+purpose+" 用途的路由，回退到了全部路由")
	}
	res["hints"] = nonNil(hints)
	// 该用户在该模型上最近的实际判定（迁移 00036 之后的记录）
	recent := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT u.created_at, COALESCE(u.purpose,''), COALESCE(u.purpose_reason,''), COALESCE(c.name,''), u.upstream_model, u.status
		 FROM usage_records u LEFT JOIN channels c ON c.id=u.channel_id
		 WHERE u.user_id::text=$1 AND u.model_slug=$2 ORDER BY u.created_at DESC LIMIT 20`, res["userId"], model); err == nil {
		for rows.Next() {
			var at time.Time
			var pu, reason, ch, up, st string
			if rows.Scan(&at, &pu, &reason, &ch, &up, &st) == nil {
				recent = append(recent, map[string]any{"at": at, "purpose": pu, "reason": reason, "channelName": ch, "upstream": up, "status": st})
			}
		}
		rows.Close()
	}
	res["recent"] = recent
	writeJSON(w, http.StatusOK, res)
}
