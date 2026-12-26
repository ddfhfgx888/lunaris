package httpapi

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// processStart 是进程启动时间，用于「系统状态」里的运行时长。
var processStart = time.Now()

// ---------- 系统状态 ----------

// systemStatus：GET /platform/system —— 运维一屏：版本与运行时长、数据库延迟与连接池、Go 运行时、
// 数据规模、渠道 / 沙箱节点健康、近 24 小时失败数、备份新鲜度（LUNARIS_BACKUP_DIR 里最新文件的修改时间）。
func (s *Server) systemStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t0 := time.Now()
	pingErr := s.DB.Ping(ctx)
	pingMs := float64(time.Since(t0).Microseconds()) / 1000
	ps := s.DB.Stat()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var users, orgs, chats, msgs int64
	_ = s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM organizations WHERE type='team'),
		(SELECT count(*) FROM chats), (SELECT count(*) FROM messages)`).Scan(&users, &orgs, &chats, &msgs)
	var chActive, chOff, nodeOK, nodeDown, nodeOff int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='active'), count(*) FILTER (WHERE status<>'active') FROM channels`).Scan(&chActive, &chOff)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE enabled AND status='ok'), count(*) FILTER (WHERE enabled AND status='down'), count(*) FILTER (WHERE NOT enabled) FROM sandbox_nodes`).Scan(&nodeOK, &nodeDown, &nodeOff)
	var req24, err24, gen24, genFail24 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status<>'done') FROM usage_records WHERE created_at>now()-interval '24 hours'`).Scan(&req24, &err24)
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='failed') FROM generations WHERE created_at>now()-interval '24 hours'`).Scan(&gen24, &genFail24)

	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.Version, "startedAt": processStart, "uptimeSeconds": int64(time.Since(processStart).Seconds()),
		"db":       map[string]any{"ok": pingErr == nil, "pingMs": pingMs, "conns": ps.TotalConns(), "inUse": ps.AcquiredConns(), "idle": ps.IdleConns(), "maxConns": ps.MaxConns()},
		"runtime":  map[string]any{"goVersion": runtime.Version(), "goroutines": runtime.NumGoroutine(), "heapMB": float64(mem.HeapAlloc) / 1048576, "sysMB": float64(mem.Sys) / 1048576, "gcCycles": mem.NumGC, "cpus": runtime.NumCPU()},
		"counts":   map[string]any{"users": users, "teamOrgs": orgs, "chats": chats, "messages": msgs},
		"channels": map[string]any{"active": chActive, "disabled": chOff},
		"nodes":    map[string]any{"ok": nodeOK, "down": nodeDown, "disabled": nodeOff},
		"last24h":  map[string]any{"requests": req24, "failedRequests": err24, "generations": gen24, "failedGenerations": genFail24},
		"backup":   backupStatus(os.Getenv("LUNARIS_BACKUP_DIR")),
	})
}

// backupStatus 读备份目录里最新文件的修改时间；未配置或读不到时如实说明，不假装正常。
func backupStatus(dir string) map[string]any {
	if dir == "" {
		return map[string]any{"configured": false}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return map[string]any{"configured": true, "error": "备份目录无法读取"}
	}
	var newest time.Time
	var name string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().After(newest) {
			newest, name = fi.ModTime(), e.Name()
		}
	}
	if name == "" {
		return map[string]any{"configured": true, "error": "备份目录里还没有文件"}
	}
	return map[string]any{"configured": true, "latestFile": filepath.Base(name), "latestAt": newest, "ageHours": time.Since(newest).Hours()}
}

// ---------- CSV ----------

func writeCSV(w http.ResponseWriter, name string, head []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("\xEF\xBB\xBF")) // BOM：Excel 正确识别 UTF-8
	cw := csv.NewWriter(w)
	_ = cw.Write(head)
	for _, r := range rows {
		for i, c := range r { // 防 CSV 公式注入
			if c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
				r[i] = "'" + c
			}
		}
		_ = cw.Write(r)
	}
	cw.Flush()
}

// likePattern 把用户输入变成安全的 LIKE 子串模式（转义 \ % _，并转小写）。
func likePattern(v string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(v)) + "%"
}

// usageExport：GET /platform/usage/export?days=30 —— 逐条用量明细 CSV（最多 5 万行）。
func (s *Server) usageExport(w http.ResponseWriter, r *http.Request) {
	days, ok := queryDays(r, 30)
	if !ok {
		writeErr(w, http.StatusBadRequest, "request.invalid", "days 需在 1 到 365 之间")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT x.created_at, u.email, x.model_slug, x.input_tokens, x.output_tokens, x.cost_micro, x.latency_ms, x.status
		 FROM usage_records x JOIN users u ON u.id=x.user_id WHERE x.created_at>now()-make_interval(days=>$1) ORDER BY x.id DESC LIMIT 50000`, days)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var at time.Time
		var email, model, status string
		var in, o, lat int
		var cost int64
		if rows.Scan(&at, &email, &model, &in, &o, &cost, &lat, &status) == nil {
			out = append(out, []string{at.Format(time.RFC3339), email, model, strconv.Itoa(in), strconv.Itoa(o), strconv.FormatFloat(amtOf(cost), 'f', -1, 64), strconv.Itoa(lat), status})
		}
	}
	s.audit(r, "export.usage", "usage", "", map[string]any{"days": days, "rows": len(out)})
	writeCSV(w, "usage.csv", []string{"时间", "用户", "模型", "输入 tokens", "输出 tokens", "金额(" + s.currencyOf(r.Context()) + ")", "耗时 ms", "状态"}, out)
}

// ---------- 用户：搜索 / 分页 / 导出 / 强制下线 ----------

// userFilter 从查询串生成 WHERE（q=邮箱子串，status=状态）。
func userFilter(r *http.Request) (string, []any) {
	where, args := "TRUE", []any{}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		args = append(args, likePattern(q))
		where += fmt.Sprintf(" AND lower(u.email) LIKE $%d", len(args))
	}
	if st := r.URL.Query().Get("status"); st == "active" || st == "pending" || st == "disabled" {
		args = append(args, st)
		where += fmt.Sprintf(" AND u.status=$%d", len(args))
	}
	return where, args
}

// listUsers：GET /platform/users?q=&status=&limit=&offset=&format=csv
func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	where, args := userFilter(r)
	csvOut := r.URL.Query().Get("format") == "csv"
	limit, offset := 50, 0
	if v, _ := strconv.Atoi(r.URL.Query().Get("limit")); v > 0 && v <= 200 {
		limit = v
	}
	if v, _ := strconv.Atoi(r.URL.Query().Get("offset")); v > 0 {
		offset = v
	}
	if csvOut {
		limit, offset = 100000, 0
	}
	var total int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users u WHERE `+where, args...).Scan(&total)
	args = append(args, limit, offset)
	rows, err := s.DB.Query(ctx,
		`SELECT u.id, u.email, u.status, u.platform_role, u.created_at, COALESCE(a.balance,0), COALESCE(a.balance_micro,0),
		   (SELECT max(last_seen_at) FROM user_sessions WHERE user_id=u.id),
		   (SELECT count(*) FROM user_sessions WHERE user_id=u.id AND revoked_at IS NULL AND expires_at>now()), u.limits_reset_at,
		   (SELECT public_id FROM user_avatars WHERE user_id=u.id),u.boost_5h,u.boost_7d,u.boost_until
		 FROM users u LEFT JOIN credit_accounts a ON a.user_id=u.id WHERE `+where+
			fmt.Sprintf(` ORDER BY u.created_at DESC, u.id LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	var ids []string
	var boosts []quotaIncrease
	var csvRows [][]string
	for rows.Next() {
		var id, email, status, role string
		var at time.Time
		var seen *time.Time
		var bal, balM int64
		var sess int
		var resetAt *time.Time
		var avatar *string
		var boost quotaIncrease
		if rows.Scan(&id, &email, &status, &role, &at, &bal, &balM, &seen, &sess, &resetAt, &avatar, &boost.five, &boost.seven, &boost.until) != nil {
			continue
		}
		ids = append(ids, id)
		if !csvOut {
			boosts = append(boosts, boost)
		}
		out = append(out, map[string]any{"id": id, "email": email, "status": status, "platformRole": role, "createdAt": at, "balance": bal, "balanceAmount": amtOf(balM),
			"extraCreditsAmount": amtOf(balM), "lastSeenAt": seen, "sessions": sess, "limitsResetAt": resetAt, "avatarUrl": avatarURLPtr(avatar)})
		seenS := ""
		if seen != nil {
			seenS = seen.Format(time.RFC3339)
		}
		csvRows = append(csvRows, []string{email, status, role, strconv.FormatFloat(amtOf(balM), 'f', -1, 64), at.Format(time.RFC3339), seenS})
	}
	rows.Close()
	if !csvOut { // 套餐 / 窗口用量：按本页用户批量查询（不逐个用户查库）
		cur := s.currencyOf(ctx)
		plans, used := s.userPlanBriefs(ctx, ids), s.userWindowUsed(ctx, ids)
		for i, u := range out {
			id := ids[i]
			u["plan"], u["planEndsAt"] = plans[id].json(), nil
			if p := plans[id]; p != nil && !p.IsDefault {
				u["planEndsAt"] = p.EndsAt
			}
			u["windows"] = windowsJSON(plans[id], used[id], cur, boosts[i])
		}
	}
	if csvOut {
		s.audit(r, "export.users", "user", "", map[string]any{"rows": len(csvRows)})
		writeCSV(w, "users.csv", []string{"邮箱", "状态", "平台角色", "余额(" + s.currencyOf(ctx) + ")", "注册时间", "最近活跃"}, csvRows)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "limit": limit, "offset": offset, "currency": s.currencyOf(ctx)})
}

// logoutUser：POST /platform/users/{id}/logout —— 吊销该用户的全部登录（访问令牌、刷新令牌、代理令牌），并断开正在进行的连接。API Key 不受影响。
func (s *Server) logoutUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var exists bool
	if s.DB.QueryRow(r.Context(), `SELECT true FROM users WHERE id=$1`, id).Scan(&exists) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	revoked, err := revokeLogins(r.Context(), s.DB, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "user.logout_all", "user", id, map[string]any{"revoked": revoked})
	s.cutUser(id, "登录已失效，请重新登录")
	writeJSON(w, http.StatusOK, map[string]any{"revoked": revoked})
}

// resetLimits：POST /platform/users/{id}/reset-limits —— 重置该用户的 5 小时 / 7 天用量窗口（此后窗口只统计这个时刻之后的用量）。
func (s *Server) resetLimits(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var at time.Time
	if !uuidRe.MatchString(id) || s.DB.QueryRow(r.Context(), `UPDATE users SET limits_reset_at=now() WHERE id=$1 RETURNING limits_reset_at`, id).Scan(&at) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	s.audit(r, "user.reset_limits", "user", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"limitsResetAt": at})
}

// ---------- 组织：详情 / 暂停 / 改名 / 删除 ----------

func (s *Server) platformOrgDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var name, typ, status string
	var at time.Time
	if s.DB.QueryRow(ctx, `SELECT name,type,status,created_at FROM organizations WHERE id=$1 AND type='team'`, id).Scan(&name, &typ, &status, &at) != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	rows, err := s.DB.Query(ctx,
		`SELECT u.id, u.email, u.status, ro.name, m.status, m.joined_at, u.id
		 FROM org_members m JOIN users u ON u.id=m.user_id JOIN roles ro ON ro.id=m.role_id
		 WHERE m.org_id=$1 ORDER BY m.joined_at`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	members := []map[string]any{}
	for rows.Next() {
		var uid, email, ust, role, mst string
		var joined time.Time
		if rows.Scan(&uid, &email, &ust, &role, &mst, &joined, &uid) == nil {
			members = append(members, map[string]any{"userId": uid, "email": email, "userStatus": ust, "role": role, "status": mst, "joinedAt": joined})
		}
	}
	var chats, req30, cost30 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM chats WHERE org_id=$1`, id).Scan(&chats)
	_ = s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(cost_micro),0) FROM usage_records WHERE org_id=$1 AND created_at>now()-interval '30 days'`, id).Scan(&req30, &cost30)
	rows.Close()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": name, "type": typ, "status": status, "createdAt": at, "members": members, "team": s.teamBillingJSON(ctx, id),
		"chats": chats, "requests30d": req30, "cost30dAmount": amtOf(cost30), "currency": s.currencyOf(ctx)})
}

// platformPatchOrg：改名与暂停 / 恢复。暂停后成员失去该组织的一切权限（perms 与会话刷新都只认 active 组织）。
func (s *Server) platformPatchOrg(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Name   *string `json:"name"`
		Status *string `json:"status"` // active | suspended
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Status != nil && *in.Status != "active" && *in.Status != "suspended" {
		writeErr(w, http.StatusBadRequest, "org.invalid", "状态只能是 active 或 suspended")
		return
	}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || len(n) > 100 {
			writeErr(w, http.StatusBadRequest, "org.invalid", "组织名称必填，且不超过 100 字")
			return
		}
		in.Name = &n
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE organizations SET name=COALESCE($2,name), status=COALESCE($3,status) WHERE id=$1 AND type='team'`, id, in.Name, in.Status)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	s.audit(r, "org.platform_update", "org", id, in)
	w.WriteHeader(http.StatusNoContent)
}

// platformDeleteOrg 永久删除团队组织及其会话、文件等数据（外键级联）；个人组织不可删。
func (s *Server) platformDeleteOrg(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var name string
	if s.DB.QueryRow(r.Context(), `SELECT name FROM organizations WHERE id=$1 AND type='team'`, id).Scan(&name) != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	if _, err := s.DB.Exec(r.Context(), `DELETE FROM organizations WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusConflict, "org.delete_failed", "删除失败，组织下仍有无法级联清理的数据")
		return
	}
	s.audit(r, "org.delete", "org", id, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setQuotaBoost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var b struct {
		Five  *int       `json:"five"`
		Seven *int       `json:"seven"`
		Until *time.Time `json:"until"`
	}
	if !decode(w, r, &b) {
		return
	}
	now := time.Now()
	if b.Five == nil || b.Seven == nil || *b.Five < 0 || *b.Five > 500 || *b.Seven < 0 || *b.Seven > 500 ||
		((*b.Five+*b.Seven) > 0 && (b.Until == nil || !b.Until.After(now) || b.Until.After(now.Add(366*24*time.Hour)))) {
		writeErr(w, 400, "quota.invalid_boost", "临时额度增幅或有效期无效")
		return
	}
	if *b.Five+*b.Seven == 0 {
		b.Until = nil
	}
	if !uuidRe.MatchString(id) {
		writeErr(w, 404, "user.not_found", "用户不存在")
		return
	}
	result, err := s.DB.Exec(r.Context(), `UPDATE users SET boost_5h=$2,boost_7d=$3,boost_until=$4 WHERE id=$1`, id, *b.Five, *b.Seven, b.Until)
	if err != nil {
		writeErr(w, 500, "internal", "服务器错误")
		return
	}
	if result.RowsAffected() == 0 {
		writeErr(w, 404, "user.not_found", "用户不存在")
		return
	}
	s.audit(r, "user.quota_boost", "user", id, b)
	writeJSON(w, 200, b)
}

func (s *Server) quotaBoost(ctx context.Context, id string) any {
	var five, seven int
	var until time.Time
	if err := s.DB.QueryRow(ctx, "SELECT boost_5h,boost_7d,boost_until FROM users WHERE id=$1 AND boost_until>now()", id).Scan(&five, &seven, &until); err != nil {
		return nil
	}
	return map[string]any{"five": five, "seven": seven, "until": until}
}
