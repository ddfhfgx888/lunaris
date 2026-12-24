package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// 批量分流：POST /platform/routing/auto-split {chatChannelId, codeChannelId, models?, dryRun?}
// 对勾选的模型（不给 = 全部对话模型），按上游模型名匹配规则在两个渠道里各找到对应的上游模型，
// 建立两条“由分流管理”的路由：日常渠道 purposes=[chat,auxiliary]，长程渠道 purposes=[code]。
//   - 只创建 / 更新 managed='auto:chat' / 'auto:code' 的路由；管理员手工配置的路由一律不动；
//   - 目标渠道上已经有同一上游模型的手工路由：保留手工路由，不再新建（kept_manual）；
//   - 找不到对应上游模型名的跳过并列出（missing）；
//   - 幂等：重复执行结果相同（unchanged）。

var (
	autoChatPurposes = []string{purposeChat, purposeAux}
	autoCodePurposes = []string{purposeCode}
)

type splitRoute struct {
	ID, ChannelID, Upstream, Managed string
	Purposes                         []string
}

type splitSide struct {
	Role      string   `json:"-"`
	Action    string   `json:"action"` // create | update | unchanged | kept_manual | missing
	Upstream  string   `json:"upstreamName,omitempty"`
	RouteID   string   `json:"routeId,omitempty"`
	Purposes  []string `json:"purposes"`
	Reason    string   `json:"reason,omitempty"`
	channelID string
}

type splitItem struct {
	ModelID string    `json:"modelId"`
	Slug    string    `json:"slug"`
	Chat    splitSide `json:"chat"`
	Code    splitSide `json:"code"`
}

// channelNames 读取渠道上可用的上游模型名：GET {base}/models（失败时只用该渠道已有路由里的上游名）。
func (s *Server) channelNames(ctx context.Context, id string) (name string, names []string, errMsg string, ok bool) {
	var base string
	var keys [][]byte
	if s.DB.QueryRow(ctx, `SELECT name, base_url, keys_enc FROM channels WHERE id=$1`, id).Scan(&name, &base, &keys) != nil {
		return "", nil, "", false
	}
	key := ""
	for _, k := range keys {
		if v, err := s.Vault.Open(k); err == nil {
			key = v
			break
		}
	}
	if key == "" {
		errMsg = "渠道没有可用的 Key，只能匹配该渠道已有路由里的上游模型名"
	} else if list, err := s.listChannelNames(ctx, id, base, key); err != nil {
		errMsg = "读取上游模型列表失败（" + err.Error() + "），只能匹配该渠道已有路由里的上游模型名"
	} else {
		names = list
	}
	if rows, err := s.DB.Query(ctx, `SELECT DISTINCT upstream_name FROM model_routes WHERE channel_id=$1`, id); err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		rows.Close()
	}
	return name, names, errMsg, true
}

// matchUpstream 在渠道的上游模型名里找与模型对应的那个：按规范键（去厂商前缀、. _ 与 - 视为相同、保留 :free 等目录变体）比对。
// 优先该渠道已有路由在用的名字，其次与模型名完全相同（忽略大小写）的，最后按名字排序取第一个。
func matchUpstream(keys []string, names []string, prefer []string, slug string) string {
	var hits []string
	for _, n := range names {
		if slices.Contains(keys, variantKey(n)) {
			hits = append(hits, n)
		}
	}
	if len(hits) == 0 {
		return ""
	}
	for _, p := range prefer {
		for _, h := range hits {
			if strings.EqualFold(h, p) {
				return h
			}
		}
	}
	for _, h := range hits {
		if strings.EqualFold(h, slug) {
			return h
		}
	}
	slices.SortFunc(hits, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return hits[0]
}

// planSide 决定一侧（chat / code）的动作。
func planSide(role, channelID string, purposes []string, upstream string, routes []splitRoute) splitSide {
	sd := splitSide{Role: role, Purposes: purposes, Upstream: upstream, channelID: channelID}
	var auto *splitRoute
	for i := range routes {
		if routes[i].Managed == "auto:"+role {
			auto = &routes[i]
			break
		}
	}
	if upstream == "" {
		sd.Action, sd.Reason = "missing", "渠道里找不到对应的上游模型名"
		if auto != nil {
			sd.RouteID, sd.Reason = auto.ID, "渠道里找不到对应的上游模型名，保留原有的分流路由"
		}
		return sd
	}
	if auto != nil {
		sd.RouteID = auto.ID
		if auto.ChannelID == channelID && auto.Upstream == upstream && slices.Equal(auto.Purposes, purposes) {
			sd.Action = "unchanged"
		} else {
			sd.Action = "update"
		}
		return sd
	}
	for _, r := range routes {
		if r.Managed == "" && r.ChannelID == channelID && strings.EqualFold(r.Upstream, upstream) {
			sd.Action, sd.RouteID, sd.Reason = "kept_manual", r.ID, "该渠道已有这个上游模型的手工路由，保持不动"
			return sd
		}
	}
	sd.Action = "create"
	return sd
}

func (s *Server) autoSplit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChatChannelID string   `json:"chatChannelId"`
		CodeChannelID string   `json:"codeChannelId"`
		Models        []string `json:"models"`
		DryRun        bool     `json:"dryRun"`
		// CreateLines：同时为日常渠道与长程渠道各建 / 复用一个线路（路由组），显示名“快速”“经济”；默认关。新建的线路默认不允许普通用户选择
		CreateLines bool `json:"createLines"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if !uuidRe.MatchString(in.ChatChannelID) || !uuidRe.MatchString(in.CodeChannelID) {
		writeErr(w, http.StatusBadRequest, "autosplit.invalid", "请选择日常渠道和长程渠道")
		return
	}
	if strings.EqualFold(in.ChatChannelID, in.CodeChannelID) {
		writeErr(w, http.StatusBadRequest, "autosplit.invalid", "日常渠道和长程渠道不能是同一个")
		return
	}
	if len(in.Models) > 500 {
		writeErr(w, http.StatusBadRequest, "autosplit.invalid", "一次最多 500 个模型")
		return
	}
	chatName, chatNames, chatErr, ok1 := s.channelNames(ctx, in.ChatChannelID)
	codeName, codeNames, codeErr, ok2 := s.channelNames(ctx, in.CodeChannelID)
	if !ok1 || !ok2 {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}

	// 模型：指定的（slug 或 id），或者全部对话模型
	q := `SELECT m.id::text, m.slug FROM models m WHERE NOT (m.capabilities && ` + nonChatCapsSQL + `)`
	args := []any{}
	if len(in.Models) > 0 {
		q += ` AND (m.slug = ANY($1) OR m.id::text = ANY($1))`
		args = append(args, in.Models)
	}
	rows, err := s.DB.Query(ctx, q+` ORDER BY m.created_at, m.slug`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type mrow struct{ id, slug string }
	var models []mrow
	for rows.Next() {
		var m mrow
		if rows.Scan(&m.id, &m.slug) == nil {
			models = append(models, m)
		}
	}
	rows.Close()
	found := map[string]bool{}
	for _, m := range models {
		found[m.id], found[m.slug] = true, true
	}
	notFound := []string{}
	for _, x := range in.Models {
		if !found[x] {
			notFound = append(notFound, x)
		}
	}

	routesOf := func(mid string) []splitRoute {
		var out []splitRoute
		rr, err := s.DB.Query(ctx, `SELECT id::text, channel_id::text, upstream_name, managed, purposes FROM model_routes WHERE model_id=$1 ORDER BY created_at, id`, mid)
		if err != nil {
			return nil
		}
		defer rr.Close()
		for rr.Next() {
			var x splitRoute
			if rr.Scan(&x.ID, &x.ChannelID, &x.Upstream, &x.Managed, &x.Purposes) == nil {
				out = append(out, x)
			}
		}
		return out
	}

	items := []splitItem{}
	sum := map[string]int{"create": 0, "update": 0, "unchanged": 0, "kept_manual": 0, "missing": 0}
	missing := []map[string]any{}
	for _, m := range models {
		routes := routesOf(m.id)
		keys := []string{variantKey(m.slug)}
		for _, rt := range routes {
			if k := variantKey(rt.Upstream); !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		preferOn := func(ch string) []string {
			var p []string
			for _, rt := range routes {
				if rt.ChannelID == ch {
					p = append(p, rt.Upstream)
				}
			}
			return p
		}
		it := splitItem{ModelID: m.id, Slug: m.slug,
			Chat: planSide("chat", in.ChatChannelID, autoChatPurposes, matchUpstream(keys, chatNames, preferOn(in.ChatChannelID), m.slug), routes),
			Code: planSide("code", in.CodeChannelID, autoCodePurposes, matchUpstream(keys, codeNames, preferOn(in.CodeChannelID), m.slug), routes)}
		for _, sd := range []splitSide{it.Chat, it.Code} {
			sum[sd.Action]++
			if sd.Action == "missing" {
				ch := chatName
				if sd.Role == "code" {
					ch = codeName
				}
				missing = append(missing, map[string]any{"slug": m.slug, "side": sd.Role, "channelName": ch})
			}
		}
		items = append(items, it)
	}

	if !in.DryRun {
		for i := range items {
			if err := s.applySplit(ctx, &items[i]); err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "写入路由失败："+items[i].Slug)
				return
			}
		}
		s.audit(r, "routing.auto_split", "channel", in.ChatChannelID, map[string]any{"chatChannelId": in.ChatChannelID, "codeChannelId": in.CodeChannelID,
			"models": len(items), "create": sum["create"], "update": sum["update"], "unchanged": sum["unchanged"], "keptManual": sum["kept_manual"], "missing": sum["missing"]})
	}
	lines := []map[string]any{}
	if in.CreateLines {
		for _, x := range []struct{ role, ch, name, label, desc string; order int }{
			{"chat", in.ChatChannelID, chatName, "快速", "响应更快，适合日常对话", 10},
			{"code", in.CodeChannelID, codeName, "经济", "成本更低，适合长程编程与 agent 任务", 20},
		} {
			l, err := s.ensureChannelLine(ctx, x.ch, x.name, x.label, x.desc, x.order, in.DryRun)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "创建线路失败："+x.name)
				return
			}
			l["role"] = x.role
			lines = append(lines, l)
		}
		if !in.DryRun {
			s.audit(r, "routing.auto_split_lines", "channel", in.ChatChannelID, map[string]any{"lines": lines})
		}
	}
	chErr := func(id, name, msg string, n int) map[string]any {
		m := map[string]any{"id": id, "name": name, "upstreamModels": n}
		if msg != "" {
			m["warning"] = msg
		}
		return m
	}
	writeJSON(w, http.StatusOK, map[string]any{"dryRun": in.DryRun, "items": items, "summary": sum, "missing": missing, "notFound": notFound, "lines": lines,
		"chatChannel": chErr(in.ChatChannelID, chatName, chatErr, len(chatNames)), "codeChannel": chErr(in.CodeChannelID, codeName, codeErr, len(codeNames))})
}

// applySplit 在一个事务里写入一个模型两侧的分流路由，并让默认路由镜像跟随。
func (s *Server) applySplit(ctx context.Context, it *splitItem) error {
	if it.Chat.Action != "create" && it.Chat.Action != "update" && it.Code.Action != "create" && it.Code.Action != "update" {
		return nil
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, sd := range []*splitSide{&it.Chat, &it.Code} {
		switch sd.Action {
		case "create":
			err = tx.QueryRow(ctx,
				`INSERT INTO model_routes (model_id,channel_id,upstream_name,priority,weight,purposes,managed)
				 SELECT $1, c.id, $3, c.priority, c.weight, $4, $5 FROM channels c WHERE c.id=$2 RETURNING id::text`,
				it.ModelID, sd.channelID, sd.Upstream, sd.Purposes, "auto:"+sd.Role).Scan(&sd.RouteID)
		case "update":
			_, err = tx.Exec(ctx, `UPDATE model_routes SET channel_id=$2, upstream_name=$3, purposes=$4 WHERE id=$1 AND managed=$5`,
				sd.RouteID, sd.channelID, sd.Upstream, sd.Purposes, "auto:"+sd.Role)
		}
		if err != nil {
			return err
		}
	}
	syncDefaultRoute(ctx, tx, it.ModelID)
	return tx.Commit(ctx)
}
