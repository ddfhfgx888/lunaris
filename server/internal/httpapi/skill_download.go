package httpapi

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// downloadSkill 按技能 id 返回完整的技能包（上传时保存的 zip 原件，.md 单文件上传时是服务端包好的只含 SKILL.md 的 zip）。
// 可见范围和 GET /skills 一致：自己的个人技能、当前组织的组织技能、平台技能。
func (s *Server) downloadSkill(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	var name string
	var data []byte
	var sum string
	err := s.DB.QueryRow(r.Context(),
		`SELECT name, archive, sha256 FROM skills
		 WHERE id=$1 AND ((scope='user' AND owner_id=$2) OR (scope='org' AND org_id=$3) OR scope='platform')`,
		chi.URLParam(r, "id"), c.UserID, c.OrgID).Scan(&name, &data, &sum)
	if err != nil {
		writeErr(w, http.StatusNotFound, "skill.not_found", "技能不存在")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(name, `"`, "")+`.zip"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+sum+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == `"`+sum+`"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(data)
}
