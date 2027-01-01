package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

func (s *Server) listChats(w http.ResponseWriter, r *http.Request) {
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "chat" // 默认只列普通聊天，编码会话需显式 mode=code
	}
	if mode != "chat" && mode != "code" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "mode 只能是 chat 或 code")
		return
	}
	// 项目的主对话与子线程只出现在项目页：默认排除，kinds=all 时才返回
	allKinds := r.URL.Query().Get("kinds") == "all"
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, title, pinned, updated_at, project_id, device_id::text, mode, code, kind, source, team_shared FROM chats
		 WHERE EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=$2 AND m.user_id=$1 AND m.status='active') AND user_id=$1 AND org_id=$2 AND mode=$3 AND NOT archived AND NOT is_temporary AND ($4='' OR project_id::text=$4) AND ($5 OR kind='chat')
		 ORDER BY pinned DESC, updated_at DESC LIMIT 200`, claimsOf(r).UserID, claimsOf(r).OrgID, mode, r.URL.Query().Get("projectId"), allKinds)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, title, m, kind string
		var pinned bool
		var upd any
		var pid, devID, source *string
		var code json.RawMessage
		var shared bool
		if rows.Scan(&id, &title, &pinned, &upd, &pid, &devID, &m, &code, &kind, &source, &shared) == nil {
			out = append(out, map[string]any{"id": id, "title": title, "pinned": pinned, "updatedAt": upd, "projectId": pid, "deviceId": devID, "mode": m, "code": code, "kind": kind, "source": source, "teamShared": shared})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string     `json:"title"`
		IsTemporary bool       `json:"isTemporary"`
		ProjectID   *string    `json:"projectId"`
		AssistantID *string    `json:"assistantId"`
		KBIDs       []string   `json:"kbIds"`
		Mode        string     `json:"mode"`
		Code        *codeInput `json:"code"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	c := claimsOf(r)
	if in.Mode == "" {
		in.Mode = "chat"
	}
	if in.Mode != "chat" && in.Mode != "code" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "mode 只能是 chat 或 code")
		return
	}
	// 切换空间后令牌里仍是原来的团队：已被移出的人不能再在那里新建对话
	var member bool
	if s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM org_members WHERE org_id=$1 AND user_id=$2 AND status='active')`, c.OrgID, c.UserID).Scan(&member) == nil && !member {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "你已不在该组织中")
		return
	}
	// 团队项目里的普通对话默认团队可见；知识库只能选本团队的
	shared := false
	if in.ProjectID != nil {
		acc, ok := s.projectAccess(r.Context(), *in.ProjectID, c)
		if !ok {
			in.ProjectID = nil
		}
		shared = ok && acc.Team && in.Mode == "chat" && !in.IsTemporary && s.canShareToOrg(r.Context(), c.UserID, c.OrgID)
	}
	kbIDs, kbMsg := s.projectTeamFields(r.Context(), c, nil, in.KBIDs)
	if kbMsg != "" {
		writeErr(w, http.StatusBadRequest, "kb.invalid", kbMsg)
		return
	}
	if kbIDs == nil {
		kbIDs = []string{}
	}
	id := ""
	var codeJSON []byte // chat 模式为 nil → NULL
	if in.Mode == "code" {
		if s.featureDenied(w, r.Context(), c.UserID, c.OrgID, "code") {
			return
		}
		if in.Code == nil && in.ProjectID != nil { // 没传 code：沿用项目的 Code 配置
			in.Code = s.projectCodeInput(r.Context(), *in.ProjectID, c.UserID)
		}
		cs, msg := parseCodeInput(in.Code)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "request.invalid", msg)
			return
		}
		if cs.Engine == "pi" || cs.Engine == "opencode" { // 高级编码：套餐开关 codeAgent；云端还需平台开启（见 pi_engine.go）
			if st, code, msg := s.piEngineCheck(r.Context(), c.UserID, c.OrgID, cs); st != 0 {
				writeErr(w, st, code, msg)
				return
			}
		}
		// 先取得对话 ID，会话目录由它派生；克隆成功后才写入对话，失败时不留任何记录
		if err := s.DB.QueryRow(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if cs.Environment == "cloud" {
			cs.Dir = "/workspace/sessions/" + id[:8]
			var arch *archiveBundle
			if fid := strings.TrimSpace(in.Code.ArchiveFileID); fid != "" {
				// 先校验压缩包（400 / 404 / 413），再去碰沙箱
				var st int
				var code, msg string
				if arch, st, code, msg = s.loadArchiveBundle(r.Context(), c.UserID, c.OrgID, fid); st != 0 {
					writeErr(w, st, code, msg)
					return
				}
				defer arch.Close()
				cs.Archive = arch.name
			}
			if st, code, msg := s.prepareCloudDir(r.Context(), c.UserID, c.OrgID, cs, arch); st != 0 {
				writeErr(w, st, code, msg)
				return
			}
			if in.ProjectID != nil { // 项目文件写进会话目录（尽力而为）
				s.seedProjectFiles(r.Context(), c.UserID, c.OrgID, *in.ProjectID, cs.Dir)
			}
		}
		codeJSON, _ = json.Marshal(cs)
	}
	// 项目只能是自己的；助手只能是自己的或本组织共享的
	err := s.DB.QueryRow(r.Context(),
		`INSERT INTO chats (id,org_id,user_id,title,is_temporary,project_id,assistant_id,mode,code,client,team_shared,kb_ids)
		 VALUES (COALESCE(NULLIF($7,'')::uuid, gen_random_uuid()),$1,$2,$3,$4,$5::uuid,
		   (SELECT id FROM assistants WHERE id=$6::uuid AND (owner_id=$2 OR (visibility='org' AND org_id=$1 AND
		     EXISTS(SELECT 1 FROM org_members WHERE org_id=$1 AND user_id=$2 AND status='active')))),
		   $8,$9,$10,$11,$12::text[]::uuid[])
		 RETURNING id`,
		c.OrgID, c.UserID, in.Title, in.IsTemporary, in.ProjectID, in.AssistantID, id, in.Mode, codeJSON, nullIfEmpty(clientFrom(r.Context())), shared, kbIDs).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if in.Mode == "code" {
		s.audit(r, "code_session.create", "chat", id, json.RawMessage(codeJSON))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "title": in.Title, "mode": in.Mode, "code": json.RawMessage(codeJSON)})
}

// localContentError：保存下来的出错原因是中文，按界面语言返回（实时推送的那份已经翻译过）。
func localContentError(w http.ResponseWriter, status string, content json.RawMessage) json.RawMessage {
	if status != "error" || !i18n.English(w) {
		return content
	}
	var m map[string]json.RawMessage
	var msg string
	if json.Unmarshal(content, &m) != nil || json.Unmarshal(m["error"], &msg) != nil || msg == "" {
		return content
	}
	m["error"], _ = json.Marshal(i18n.Translate(msg))
	if b, err := json.Marshal(m); err == nil {
		return b
	}
	return content
}

func (s *Server) getChat(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var title, mode string
	var pinned bool
	var leaf, projectID, assistantID, parentID, tstatus, tnote *string
	var kind string
	var code json.RawMessage
	var deviceID *string
	var personaOv []byte
	var kbIDs []string
	acc, ok := s.chatAccess(r.Context(), id, claimsOf(r))
	var err error
	if ok {
		err = s.DB.QueryRow(r.Context(), `SELECT title, pinned, current_leaf_id, project_id, assistant_id, mode, code, kind, parent_chat_id, thread_status, thread_note, device_id::text, persona_override, kb_ids::text[] FROM chats WHERE id=$1`, id).
			Scan(&title, &pinned, &leaf, &projectID, &assistantID, &mode, &code, &kind, &parentID, &tstatus, &tnote, &deviceID, &personaOv, &kbIDs)
	}
	if !ok || err != nil {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT m.id, m.parent_id, m.role, m.content, m.model_slug, m.status, m.created_at, m.author_id::text, (SELECT COALESCE(NULLIF(u.display_name,''), u.email) FROM users u WHERE u.id=m.author_id)
		 FROM messages m WHERE m.chat_id=$1 ORDER BY m.created_at, m.role<>'user'`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	msgs := []map[string]any{}
	var lastMsgID string
	for rows.Next() {
		var mid, role, status string
		var parent, model, authorID, author *string
		var content json.RawMessage
		var at any
		if rows.Scan(&mid, &parent, &role, &content, &model, &status, &at, &authorID, &author) == nil {
			lastMsgID = mid
			m := map[string]any{"id": mid, "parentId": parent, "role": role, "content": localContentError(w, status, content),
				"model": model, "status": status, "createdAt": at}
			if acc.Team && authorID != nil {
				m["authorId"], m["author"] = *authorID, deref(author)
			}
			msgs = append(msgs, m)
		}
	}
	if !acc.Owner { // 别人的团队对话：不带本机设备与人格设置
		deviceID, personaOv, pinned = nil, nil, false
	}
	if leaf == nil && lastMsgID != "" {
		leaf = &lastMsgID
	}
	res := map[string]any{"teamShared": acc.Shared, "mine": acc.Owner, "team": acc.Team, "kbIds": kbIDs, "id": id, "title": title, "pinned": pinned, "currentLeafId": leaf, "projectId": projectID, "assistantId": assistantID, "mode": mode, "code": code, "messages": msgs,
		"kind": kind, "parentChatId": parentID, "threadStatus": nil, "deviceId": deviceID, "persona": personaOverrideJSON(personaOv)}
	if kind == "thread" {
		res["threadStatus"] = s.tg.effectiveStatus(id, deref(tstatus))
		res["decision"] = decisionOf(deref(tstatus), deref(tnote))
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) patchChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title         *string         `json:"title"`
		Pinned        *bool           `json:"pinned"`
		Archived      *bool           `json:"archived"`
		CurrentLeafID *string         `json:"currentLeafId"`
		DeviceID      json.RawMessage `json:"deviceId"` // 远程控制：绑定 / 切换设备；null 或 "" 解除绑定
		Persona       json.RawMessage `json:"persona"`  // 会话级人格：{mode: inherit | off | preset, presetId?}
		TeamShared    *bool           `json:"teamShared"` // 团队可见
		KBIDs         []string        `json:"kbIds"`      // 本对话引用的团队知识库
	}
	if !decode(w, r, &in) {
		return
	}
	uid := claimsOf(r).UserID
	// 团队里的对话：任何修改都要求仍是成员
	a, ok := s.chatAccess(r.Context(), chi.URLParam(r, "id"), claimsOf(r))
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	if in.TeamShared != nil || in.KBIDs != nil {
		if !s.patchChatTeam(w, r, in.TeamShared, in.KBIDs) {
			return
		}
		if !a.Owner { // 管理员只能取消共享
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if len(in.Persona) > 0 {
		if st, code, msg := s.setChatPersona(r.Context(), chi.URLParam(r, "id"), uid, in.Persona); st != 0 {
			writeErr(w, st, code, msg)
			return
		}
	}
	if len(in.DeviceID) > 0 {
		var dev *string
		if string(in.DeviceID) != "null" {
			var d string
			if json.Unmarshal(in.DeviceID, &d) != nil {
				writeErr(w, http.StatusBadRequest, "request.invalid", "deviceId 必须是字符串或 null")
				return
			}
			if d != "" {
				var ok bool
				_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id::text=$1 AND user_id=$2 AND revoked_at IS NULL)`, d, uid).Scan(&ok)
				if !uuidRe.MatchString(d) || !ok {
					writeErr(w, http.StatusNotFound, "device.not_found", "设备不存在")
					return
				}
				dev = &d
			}
		}
		tag, err := s.DB.Exec(r.Context(), `UPDATE chats SET device_id=$3::uuid WHERE id=$1 AND user_id=$2`, chi.URLParam(r, "id"), uid, dev)
		if err != nil || tag.RowsAffected() == 0 {
			writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
			return
		}
	}
	if in.CurrentLeafID != nil && !s.messageInChat(r.Context(), chi.URLParam(r, "id"), *in.CurrentLeafID) {
		writeErr(w, http.StatusBadRequest, "message.invalid_parent", "消息不属于这个对话")
		return
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE chats SET title=COALESCE($3,title), pinned=COALESCE($4,pinned), archived=COALESCE($5,archived),
		   current_leaf_id=COALESCE($6::uuid,current_leaf_id), updated_at=now()
		 WHERE id=$1 AND user_id=$2`,
		chi.URLParam(r, "id"), uid, in.Title, in.Pinned, in.Archived, in.CurrentLeafID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stopChats 中止符合条件的对话正在进行的生成；删除对话前调用，否则后台的请求会继续跑完并计费。
func (s *Server) stopChats(ctx context.Context, where string, args ...any) {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM chats WHERE `+where, args...)
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	s.tg.stop(ids...)
}

func (s *Server) deleteChat(w http.ResponseWriter, r *http.Request) {
	if a, ok := s.chatAccess(r.Context(), chi.URLParam(r, "id"), claimsOf(r)); ok && a.Owner {
		s.stopChats(r.Context(), `id=$1 OR parent_chat_id=$1`, chi.URLParam(r, "id")) // 子线程随父对话一起删除
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM chats WHERE id=$1`, chi.URLParam(r, "id"))
	}
	w.WriteHeader(http.StatusNoContent)
}

func truncate(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
