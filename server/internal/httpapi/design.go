package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// 设计系统（最小可用）：名称、颜色、字体与备注。可挂到对话或项目上，生成时拼进系统提示。

var (
	colorNameRe = regexp.MustCompile(`^[A-Za-z0-9 _-]{1,32}$`)
	colorValRe  = regexp.MustCompile(`^#([0-9A-Fa-f]{3}|[0-9A-Fa-f]{4}|[0-9A-Fa-f]{6}|[0-9A-Fa-f]{8})$`)
	fontKeys    = []string{"heading", "body", "mono"}
)

type designIn struct {
	Name   *string           `json:"name"`
	Colors map[string]string `json:"colors"`
	Fonts  map[string]string `json:"fonts"`
	Notes  *string           `json:"notes"`
}

func (in *designIn) validate(create bool) string {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if l := utf8.RuneCountInString(n); l < 1 || l > 60 {
			return "名称需为 1 到 60 个字"
		}
		in.Name = &n
	} else if create {
		return "名称必填"
	}
	if len(in.Colors) > 24 {
		return "颜色最多 24 个"
	}
	for k, v := range in.Colors {
		if !colorNameRe.MatchString(k) || !colorValRe.MatchString(v) {
			return "颜色名只能含字母、数字、空格、下划线和连字符（最长 32），颜色值必须是 #RGB / #RRGGBB / #RRGGBBAA"
		}
	}
	for k, v := range in.Fonts {
		if !slices.Contains(fontKeys, k) || utf8.RuneCountInString(v) > 64 || strings.ContainsAny(v, "\r\n") {
			return "fonts 只能含 heading、body、mono，字体名不超过 64 个字符"
		}
	}
	if in.Notes != nil && utf8.RuneCountInString(*in.Notes) > 4000 {
		return "备注不超过 4000 字"
	}
	return ""
}

type designRow struct {
	ID, Name, Notes string
	Colors, Fonts   json.RawMessage
	UpdatedAt       time.Time
}

func (d designRow) json() map[string]any {
	return map[string]any{"id": d.ID, "name": d.Name, "colors": d.Colors, "fonts": d.Fonts, "notes": d.Notes, "updatedAt": d.UpdatedAt}
}

const designCols = `id::text, name, colors, fonts, notes, updated_at`

func scanDesign(row interface{ Scan(...any) error }) (designRow, error) {
	var d designRow
	err := row.Scan(&d.ID, &d.Name, &d.Colors, &d.Fonts, &d.Notes, &d.UpdatedAt)
	return d, err
}

func (s *Server) listDesigns(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(), `SELECT `+designCols+` FROM design_systems WHERE owner_id=$1 AND org_id=$2 ORDER BY created_at DESC`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if d, err := scanDesign(rows); err == nil {
			out = append(out, d.json())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) getDesign(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	d, err := scanDesign(s.DB.QueryRow(r.Context(), `SELECT `+designCols+` FROM design_systems WHERE id::text=$1 AND owner_id=$2 AND org_id=$3`, chi.URLParam(r, "id"), c.UserID, c.OrgID))
	if err != nil {
		writeErr(w, http.StatusNotFound, "design.not_found", "设计系统不存在")
		return
	}
	writeJSON(w, http.StatusOK, d.json())
}

func (s *Server) createDesign(w http.ResponseWriter, r *http.Request) {
	var in designIn
	if !decode(w, r, &in) {
		return
	}
	if msg := in.validate(true); msg != "" {
		writeErr(w, http.StatusBadRequest, "design.invalid", msg)
		return
	}
	if in.Colors == nil {
		in.Colors = map[string]string{}
	}
	if in.Fonts == nil {
		in.Fonts = map[string]string{}
	}
	colors, _ := json.Marshal(in.Colors)
	fonts, _ := json.Marshal(in.Fonts)
	c := claimsOf(r)
	var n int
	_ = s.DB.QueryRow(r.Context(), `SELECT count(*) FROM design_systems WHERE owner_id=$1`, c.UserID).Scan(&n)
	if n >= 50 {
		writeErr(w, http.StatusConflict, "design.limit", "设计系统最多 50 个")
		return
	}
	var id string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO design_systems (org_id,owner_id,name,colors,fonts,notes) VALUES ($1,$2,$3,$4,$5,COALESCE($6,'')) RETURNING id`,
		c.OrgID, c.UserID, *in.Name, colors, fonts, in.Notes).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) patchDesign(w http.ResponseWriter, r *http.Request) {
	var in designIn
	if !decode(w, r, &in) {
		return
	}
	if msg := in.validate(false); msg != "" {
		writeErr(w, http.StatusBadRequest, "design.invalid", msg)
		return
	}
	var colors, fonts any
	if in.Colors != nil {
		colors, _ = json.Marshal(in.Colors)
	}
	if in.Fonts != nil {
		fonts, _ = json.Marshal(in.Fonts)
	}
	c := claimsOf(r)
	tag, _ := s.DB.Exec(r.Context(),
		`UPDATE design_systems SET name=COALESCE($4,name), colors=COALESCE($5::jsonb,colors), fonts=COALESCE($6::jsonb,fonts), notes=COALESCE($7,notes), updated_at=now()
		 WHERE id::text=$1 AND owner_id=$2 AND org_id=$3`, chi.URLParam(r, "id"), c.UserID, c.OrgID, in.Name, colors, fonts, in.Notes)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "design.not_found", "设计系统不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteDesign(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM design_systems WHERE id::text=$1 AND owner_id=$2`, chi.URLParam(r, "id"), c.UserID)
	w.WriteHeader(http.StatusNoContent)
}

// setDesignOn 把设计系统挂到对话或项目上（table 只会是这两个固定值）。
func (s *Server) setDesignOn(w http.ResponseWriter, r *http.Request, table, ownerCol string) {
	var in struct {
		DesignSystemID *string `json:"designSystemId"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	if in.DesignSystemID != nil && *in.DesignSystemID != "" {
		var ok bool
		_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM design_systems WHERE id::text=$1 AND owner_id=$2)`, *in.DesignSystemID, c.UserID).Scan(&ok)
		if !ok {
			writeErr(w, http.StatusBadRequest, "design.not_found", "设计系统不存在")
			return
		}
	} else {
		in.DesignSystemID = nil
	}
	tag, _ := s.DB.Exec(r.Context(), `UPDATE `+table+` SET design_system_id=$3::uuid WHERE id::text=$1 AND `+ownerCol+`=$2`, chi.URLParam(r, "id"), c.UserID, in.DesignSystemID)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "对话或项目不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getDesignOn(w http.ResponseWriter, r *http.Request, table, ownerCol string) {
	c := claimsOf(r)
	var id *string
	if s.DB.QueryRow(r.Context(), `SELECT design_system_id::text FROM `+table+` WHERE id::text=$1 AND `+ownerCol+`=$2`, chi.URLParam(r, "id"), c.UserID).Scan(&id) != nil {
		writeErr(w, http.StatusNotFound, "not_found", "对话或项目不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"designSystemId": id})
}

func (s *Server) getChatDesign(w http.ResponseWriter, r *http.Request) {
	s.getDesignOn(w, r, "chats", "user_id")
}
func (s *Server) setChatDesign(w http.ResponseWriter, r *http.Request) {
	s.setDesignOn(w, r, "chats", "user_id")
}
func (s *Server) getProjectDesign(w http.ResponseWriter, r *http.Request) {
	s.getDesignOn(w, r, "projects", "owner_id")
}
func (s *Server) setProjectDesign(w http.ResponseWriter, r *http.Request) {
	s.setDesignOn(w, r, "projects", "owner_id")
}

// designPrompt 生成要拼进系统提示的设计系统说明：对话上的优先，其次是项目上的；没有则为空。
func (s *Server) designPrompt(ctx context.Context, chatID string, projectID *string) string {
	var name, notes string
	var colors, fonts json.RawMessage
	err := s.DB.QueryRow(ctx,
		`SELECT d.name, d.colors, d.fonts, d.notes FROM design_systems d
		 WHERE d.id = COALESCE((SELECT design_system_id FROM chats WHERE id::text=$1), (SELECT design_system_id FROM projects WHERE id::text=$2))`,
		chatID, projectID).Scan(&name, &colors, &fonts, &notes)
	if err != nil {
		return ""
	}
	var cm, fm map[string]string
	_ = json.Unmarshal(colors, &cm)
	_ = json.Unmarshal(fonts, &fm)
	var sb strings.Builder
	fmt.Fprintf(&sb, "用户选定了设计系统「%s」。生成网页、SVG、幻灯片等视觉产物（artifact）时请遵循它：", name)
	if len(cm) > 0 {
		keys := make([]string, 0, len(cm))
		for k := range cm {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		sb.WriteString("\n颜色：")
		for _, k := range keys {
			fmt.Fprintf(&sb, " %s=%s;", k, cm[k])
		}
	}
	for _, k := range fontKeys {
		if v := fm[k]; v != "" {
			fmt.Fprintf(&sb, "\n字体（%s）：%s", k, v)
		}
	}
	if strings.TrimSpace(notes) != "" {
		sb.WriteString("\n备注：" + notes)
	}
	return sb.String()
}
