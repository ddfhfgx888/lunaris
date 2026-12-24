package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// 设备管理：GET /me/devices（GET /desktop/devices 为别名）、PATCH / DELETE /me/devices/{id}、GET /me/remote-audit。

func (s *Server) countDevices(ctx context.Context, uid string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM devices WHERE user_id=$1 AND revoked_at IS NULL`, uid).Scan(&n)
	return
}

func (s *Server) countRemoteCallsToday(ctx context.Context, uid string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM remote_audit WHERE user_id=$1 AND created_at >= `+todayStartSQL, uid).Scan(&n)
	return
}

// remoteLevel 是套餐允许的远程档：off | read（只读）| full。
func remoteLevel(g effPlan) string {
	switch {
	case !g.feature("remoteControl"):
		return "off"
	case !g.feature("remoteWrite"):
		return "read"
	}
	return "full"
}

// effectiveRemoteMode 是这台设备当前对远程实际生效的档：电脑端上限、套餐、阶段 1（只读）三者取最低。
func effectiveRemoteMode(deviceMax, level string) string {
	if level == "off" {
		return ""
	}
	_ = deviceMax // 阶段 2 才开放 ask / auto；阶段 1 一律只读
	return "plan"
}

// legacyPublicID 给旧客户端连接一个不可逆的展示 id：旧连接的 deviceId 只有它自己和服务端知道，用来证明“本机来源”，所以不能出现在列表里。
func legacyPublicID(deviceID string) string {
	h := sha256.Sum256([]byte("legacy:" + deviceID))
	return "legacy-" + hex.EncodeToString(h[:6])
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	g := s.planGate(ctx, uid, claimsOf(r).OrgID)
	level := remoteLevel(g)
	proof := r.Header.Get("X-Device-Proof")
	live := map[string]*wsConn{}
	var legacy []*wsConn
	for _, c := range s.hub.list(uid) {
		if c.legacy() {
			legacy = append(legacy, c)
		} else if !c.isClosed() {
			live[c.deviceID] = c
		}
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, platform, version, proto, remote_enabled, remote_max, roots, created_at, last_seen_at
		FROM devices WHERE user_id=$1 AND revoked_at IS NULL ORDER BY created_at`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, platform, version, rmax string
		var proto int
		var enabled bool
		var rootsRaw []byte
		var created time.Time
		var seen *time.Time
		if rows.Scan(&id, &name, &platform, &version, &proto, &enabled, &rmax, &rootsRaw, &created, &seen) != nil {
			continue
		}
		var roots []wsRoot
		_ = json.Unmarshal(rootsRaw, &roots)
		tools, remoteTools := []string{}, []string{}
		online, busy, current := false, false, false
		if c := live[id]; c != nil {
			st, ts := c.snapshot()
			online, busy = true, c.busyChat() != ""
			enabled, rmax, roots = st.RemoteEnabled, st.RemoteMode, st.Roots
			if st.AppVersion != "" {
				version = st.AppVersion
			}
			for _, t := range ts {
				tools = append(tools, t.Name)
				if remoteReadOnlyTools[t.Name] {
					remoteTools = append(remoteTools, t.Name)
				}
			}
			current = proof != "" && proof == c.localToken
		}
		labels := []map[string]string{}
		for _, rt := range roots {
			labels = append(labels, map[string]string{"id": rt.ID, "label": rt.Label})
		}
		reason := ""
		switch {
		case level == "off":
			reason = "plan"
		case !online:
			reason = "offline"
		case !enabled:
			reason = "remote_disabled"
		case len(roots) == 0:
			reason = "no_roots"
		case busy:
			reason = "busy"
		}
		out = append(out, map[string]any{
			"id": id, "deviceId": id, "name": name, "platform": platform, "version": version, "proto": proto, "legacy": false,
			"online": online, "busy": busy, "current": current, "remoteEnabled": enabled, "remoteMode": rmax, "roots": labels, "tools": tools,
			"capabilities": map[string]any{"remote": level != "off", "readOnly": true, "mode": effectiveRemoteMode(rmax, level), "remoteTools": remoteTools},
			"selectable":   reason == "", "unavailableReason": reason, "lastSeenAt": seen, "createdAt": created,
		})
	}
	// 旧客户端（proto=1）：只能本机自用，不能被远程选中；只给展示用的 id
	for _, c := range legacy {
		_, ts := c.snapshot()
		tools := []string{}
		for _, t := range ts {
			tools = append(tools, t.Name)
		}
		pid := legacyPublicID(c.deviceID)
		out = append(out, map[string]any{
			"id": pid, "deviceId": pid, "name": c.name, "platform": "windows", "version": "", "proto": 1, "legacy": true,
			"online": true, "busy": false, "current": false, "remoteEnabled": false, "remoteMode": "", "roots": []any{}, "tools": tools,
			"capabilities": map[string]any{"remote": false, "readOnly": true, "mode": "", "remoteTools": []string{}},
			"selectable":   false, "unavailableReason": "legacy", "lastSeenAt": nil, "createdAt": nil,
		})
	}
	maxDev := g.limits().MaxDevices
	if maxDev <= 0 {
		maxDev = defaultMaxDevices
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "remote": map[string]any{
		"level": level, "maxDevices": maxDev, "remoteCallsPerDay": g.limits().RemoteCallsPerDay, "remoteCallsToday": s.countRemoteCallsToday(ctx, uid),
	}})
}

// PATCH /me/devices/{id}：改名。
func (s *Server) patchDevice(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	var in struct {
		Name *string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "device.not_found", "设备不存在")
		return
	}
	if in.Name == nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "缺少 name")
		return
	}
	name := strings.TrimSpace(*in.Name)
	if name == "" || utf8.RuneCountInString(name) > 60 || strings.ContainsAny(name, "\r\n") {
		writeErr(w, http.StatusBadRequest, "request.invalid", "名称必填，不超过 60 个字符且不能换行")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE devices SET name=$3 WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, uid, name)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "device.not_found", "设备不存在")
		return
	}
	for _, c := range s.hub.list(uid) {
		if !c.legacy() && c.deviceID == id {
			c.mu.Lock()
			c.name = name
			c.mu.Unlock()
		}
	}
	s.audit(r, "device.rename", "device", id, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /me/devices/{id}：解绑并吊销，在线则立即断开（电脑端收到 error{code:"device.revoked"}）。
func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "device.not_found", "设备不存在")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE devices SET revoked_at=now() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, uid)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "device.not_found", "设备不存在")
		return
	}
	s.hub.kick(uid, id, "device.revoked", "这台电脑已被解绑")
	s.audit(r, "device.revoke", "device", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// GET /me/remote-audit?limit=&before=&deviceId=：自己的远程操作记录，按 id 倒序分页（before 为上一页最后一条的 id）。
func (s *Server) listRemoteAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	var dev any
	if d := q.Get("deviceId"); d != "" {
		if !uuidRe.MatchString(d) {
			writeErr(w, http.StatusBadRequest, "request.invalid", "deviceId 无效")
			return
		}
		dev = d
	}
	rows, err := s.DB.Query(r.Context(), `SELECT id, device_id::text, device_name, chat_id::text, origin_platform, tool, args_summary, args_hash,
		result_summary, result_hash, result_chars, confirm, result, COALESCE(error,''), duration_ms, created_at
		FROM remote_audit WHERE user_id=$1 AND ($2::bigint = 0 OR id < $2) AND ($3::uuid IS NULL OR device_id=$3)
		ORDER BY id DESC LIMIT $4`, claimsOf(r).UserID, before, dev, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	var last int64
	for rows.Next() {
		var id int64
		var devID, chatID *string
		var devName, plat, tool, as, ah, rs, rh, confirm, result, errS string
		var chars, dur int
		var at time.Time
		if rows.Scan(&id, &devID, &devName, &chatID, &plat, &tool, &as, &ah, &rs, &rh, &chars, &confirm, &result, &errS, &dur, &at) != nil {
			continue
		}
		last = id
		out = append(out, map[string]any{"id": id, "deviceId": devID, "deviceName": devName, "chatId": chatID, "originPlatform": plat, "tool": tool,
			"argsSummary": as, "argsHash": ah, "resultSummary": rs, "resultHash": rh, "resultChars": chars, "confirm": confirm, "result": result,
			"error": errS, "durationMs": dur, "createdAt": at})
	}
	var next any
	if len(out) == limit {
		next = strconv.FormatInt(last, 10)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "nextBefore": next})
}
