package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

type artifactSnap struct {
	Identifier, Title, Type, Content string
}

// findArtifact 取指定对话里某个产物的最新版本（对话必须是该用户自己的）。
func (s *Server) findArtifact(ctx context.Context, uid, chatID, identifier string) (snap artifactSnap, chatTitle string, ok bool) {
	rows, err := s.DB.Query(ctx,
		`SELECT m.content->>'text', ch.title FROM messages m JOIN chats ch ON ch.id=m.chat_id
		 WHERE ch.id::text=$1 AND ch.user_id=$2 AND m.role='assistant' AND m.status IN ('done','stopped') AND m.content->>'text' LIKE '%<artifact %'`+ownTeamChatOK+`
		 ORDER BY m.created_at DESC LIMIT 100`, chatID, uid)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if rows.Scan(&text, &chatTitle) != nil {
			continue
		}
		found := false
		for _, m := range artifactRe.FindAllStringSubmatch(text, -1) { // 同一条消息里后出现的版本更新
			attrs := map[string]string{}
			for _, a := range attrRe.FindAllStringSubmatch(m[1], -1) {
				attrs[strings.ToLower(a[1])] = a[2]
			}
			id := attrs["identifier"]
			if id == "" {
				id = "artifact"
			}
			if id != identifier {
				continue
			}
			typ := strings.ToLower(attrs["type"])
			if typ == "" {
				typ = "code"
			}
			ttl := attrs["title"]
			if ttl == "" {
				ttl = id
			}
			content := strings.Trim(m[2], "\n")
			content = cutBytes(content, 4<<20)
			snap = artifactSnap{id, ttl, typ, content}
			found = true
		}
		if found {
			return snap, chatTitle, true
		}
	}
	return
}

// shareArtifact：把产物当前内容的快照分享给同组织的另一位成员。
func (s *Server) shareArtifact(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "artifactShare") {
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请填写对方的邮箱")
		return
	}
	chatID, ident := chi.URLParam(r, "chatId"), chi.URLParam(r, "identifier")
	snap, chatTitle, ok := s.findArtifact(ctx, c.UserID, chatID, ident)
	if !ok {
		writeErr(w, http.StatusNotFound, "artifact.not_found", "产物不存在")
		return
	}
	var toID string
	if s.DB.QueryRow(ctx,
		`SELECT u.id FROM users u JOIN org_members m ON m.user_id=u.id AND m.org_id=$2 AND m.status='active' WHERE u.email=$1 AND u.status='active'`,
		email, c.OrgID).Scan(&toID) != nil {
		writeErr(w, http.StatusNotFound, "share.user_not_found", "当前组织里没有这个成员")
		return
	}
	if toID == c.UserID {
		writeErr(w, http.StatusBadRequest, "share.self", "不能分享给自己")
		return
	}
	var id string
	err := s.DB.QueryRow(ctx,
		`INSERT INTO shared_artifacts (org_id,from_user_id,to_user_id,chat_id,chat_title,identifier,title,type,content) VALUES ($1,$2,$3,$4::uuid,$5,$6,$7,$8,$9)
		 ON CONFLICT (from_user_id,to_user_id,chat_id,identifier) WHERE chat_id IS NOT NULL
		 DO UPDATE SET title=EXCLUDED.title, type=EXCLUDED.type, content=EXCLUDED.content, chat_title=EXCLUDED.chat_title, org_id=EXCLUDED.org_id, created_at=now()
		 RETURNING id`,
		c.OrgID, c.UserID, toID, chatID, chatTitle, snap.Identifier, snap.Title, snap.Type, snap.Content).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "artifact.share", "shared_artifact", id, map[string]any{"to": toID, "identifier": snap.Identifier})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// listSharedArtifacts：scope=shared 返回别人分享给我的，scope=sent 返回我分享出去的。
func (s *Server) listSharedArtifacts(w http.ResponseWriter, r *http.Request, scope string) {
	c := claimsOf(r)
	mine, other := "to_user_id", "from_user_id"
	if scope == "sent" {
		mine, other = "from_user_id", "to_user_id"
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT a.id, a.`+other+`, u.email, COALESCE(u.display_name,''), a.chat_title, a.identifier, a.title, a.type, a.content, a.created_at
		 FROM shared_artifacts a JOIN users u ON u.id=a.`+other+`
		 WHERE a.`+mine+`=$1 AND a.org_id=$2 ORDER BY a.created_at DESC LIMIT 300`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, uid, email, name, chatTitle, ident, title, typ, content string
		var at time.Time
		if rows.Scan(&id, &uid, &email, &name, &chatTitle, &ident, &title, &typ, &content, &at) != nil {
			continue
		}
		who := map[string]any{"id": uid, "email": email, "displayName": name}
		item := map[string]any{"id": id, "identifier": ident, "title": title, "type": typ, "content": content, "chatTitle": chatTitle, "sharedAt": at, "shared": true}
		if scope == "sent" {
			item["sharedTo"] = who
		} else {
			item["sharedBy"] = who
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// deleteSharedArtifact：接收方移除，或分享者取消分享。
func (s *Server) deleteSharedArtifact(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM shared_artifacts WHERE id::text=$1 AND (to_user_id=$2 OR from_user_id=$2)`, chi.URLParam(r, "id"), c.UserID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "artifact.not_found", "分享不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
