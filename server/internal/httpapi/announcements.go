package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 三端富内容公告（Web / Windows / macOS / Android）：
// 支持多种内容区块：markdown（富文本）、image（配图）、highlights（核心指标卡）、models（可一键切换的模型特惠卡）、action（快捷按钮）。

type announcementBlock struct {
	Type       string `json:"type"`                 // markdown | image | highlights | models | action
	Text       string `json:"text,omitempty"`       // markdown
	URL        string `json:"url,omitempty"`        // image
	Caption    string `json:"caption,omitempty"`    // image
	Label      string `json:"label,omitempty"`      // action
	ActionType string `json:"actionType,omitempty"` // select_model | open_url | open_settings
	Target     string `json:"target,omitempty"`     // model slug / url / settings tab
	Items      []struct {
		Label string `json:"label,omitempty"`
		Value string `json:"value,omitempty"`
		Slug  string `json:"slug,omitempty"`
		Badge string `json:"badge,omitempty"`
		Note  string `json:"note,omitempty"`
	} `json:"items,omitempty"`
}

type announcementRow struct {
	ID          string
	Title       string
	Summary     string
	Kind        string
	DisplayMode string
	Blocks      json.RawMessage
	Platforms   []string
	PlanIDs     []string
	Pinned      bool
	Dismissible bool
	Enabled     bool
	StartsAt    *time.Time
	EndsAt      *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Dismissed   bool
}

const annCols = `a.id::text, a.title, a.summary, a.kind, a.display_mode, a.blocks, a.platforms, COALESCE(a.plan_ids::text[], '{}'),
	a.pinned, a.dismissible, a.enabled, a.starts_at, a.ends_at, a.created_at, a.updated_at`

func (a *announcementRow) status(now time.Time) string {
	if !a.Enabled {
		return "disabled"
	}
	if a.StartsAt != nil && now.Before(*a.StartsAt) {
		return "scheduled"
	}
	if a.EndsAt != nil && !now.Before(*a.EndsAt) {
		return "expired"
	}
	return "active"
}

func (a *announcementRow) jsonMap(includeAdmin bool) map[string]any {
	var blocks any = []any{}
	if len(a.Blocks) > 0 {
		blocks = a.Blocks
	}
	m := map[string]any{
		"id": a.ID, "title": a.Title, "summary": a.Summary, "kind": a.Kind, "displayMode": a.DisplayMode,
		"blocks": blocks, "platforms": nonNil(a.Platforms), "pinned": a.Pinned, "dismissible": a.Dismissible,
		"startsAt": a.StartsAt, "endsAt": a.EndsAt, "updatedAt": a.UpdatedAt, "dismissed": a.Dismissed,
	}
	if includeAdmin {
		m["enabled"] = a.Enabled
		m["planIds"] = nonNil(a.PlanIDs)
		m["status"] = a.status(time.Now())
		m["createdAt"] = a.CreatedAt
	}
	return m
}

// ---------- 用户端 ----------

func (s *Server) listAnnouncements(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	plat := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	showAll := r.URL.Query().Get("all") == "1"
	planID := strings.ToLower(s.planIDFor(ctx, c.UserID, c.OrgID))

	rows, err := s.DB.Query(ctx,
		`SELECT `+annCols+`, (d.announcement_id IS NOT NULL) AS dismissed
		 FROM announcements a
		 LEFT JOIN announcement_dismissals d ON d.announcement_id=a.id AND d.user_id=$1
		 WHERE a.enabled
		   AND (a.starts_at IS NULL OR a.starts_at <= now())
		   AND (a.ends_at IS NULL OR a.ends_at > now())
		 ORDER BY a.pinned DESC, a.created_at DESC`, c.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var a announcementRow
		if rows.Scan(&a.ID, &a.Title, &a.Summary, &a.Kind, &a.DisplayMode, &a.Blocks, &a.Platforms, &a.PlanIDs,
			&a.Pinned, &a.Dismissible, &a.Enabled, &a.StartsAt, &a.EndsAt, &a.CreatedAt, &a.UpdatedAt, &a.Dismissed) != nil {
			continue
		}
		if len(a.Platforms) > 0 && plat != "" && !slices.Contains(a.Platforms, plat) {
			continue
		}
		if len(a.PlanIDs) > 0 && (planID == "" || !slices.Contains(a.PlanIDs, planID)) {
			continue
		}
		if !showAll && a.Dismissed && a.Dismissible {
			continue
		}
		out = append(out, a.jsonMap(false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) dismissAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "announcement.not_found", "公告不存在")
		return
	}
	_, _ = s.DB.Exec(r.Context(),
		`INSERT INTO announcement_dismissals (announcement_id, user_id, dismissed_at) VALUES ($1, $2, now())
		 ON CONFLICT (announcement_id, user_id) DO UPDATE SET dismissed_at=now()`,
		id, claimsOf(r).UserID)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 管理端 ----------

type announcementIn struct {
	Title       *string              `json:"title"`
	Summary     *string              `json:"summary"`
	Kind        *string              `json:"kind"`
	DisplayMode *string              `json:"displayMode"`
	Blocks      *[]announcementBlock `json:"blocks"`
	Platforms   *[]string            `json:"platforms"`
	PlanIDs     *[]string            `json:"planIds"`
	Pinned      *bool                `json:"pinned"`
	Dismissible *bool                `json:"dismissible"`
	Enabled     *bool                `json:"enabled"`
	StartsAt    nullable[string]     `json:"startsAt"`
	EndsAt      nullable[string]     `json:"endsAt"`
}

func validateBlocks(blocks []announcementBlock) ([]byte, string) {
	if len(blocks) > 20 {
		return nil, "内容区块最多 20 个"
	}
	for _, b := range blocks {
		switch b.Type {
		case "markdown", "image", "highlights", "models", "action":
		default:
			return nil, "未知的区块类型：" + b.Type
		}
		if b.Type == "image" && b.URL != "" && !strings.HasPrefix(b.URL, "https://") && !strings.HasPrefix(b.URL, "http://") && !strings.HasPrefix(b.URL, "/") {
			return nil, "图片地址必须为 http(s) 或站内路径"
		}
		if b.Type == "action" && b.ActionType == "open_url" && b.Target != "" && !strings.HasPrefix(b.Target, "https://") && !strings.HasPrefix(b.Target, "http://") && !strings.HasPrefix(b.Target, "/") {
			return nil, "跳转链接必须为 http(s) 或站内路径"
		}
	}
	raw, _ := json.Marshal(blocks)
	return raw, ""
}

func cleanPlatforms(in []string) ([]string, string) {
	valid := []string{"web", "windows", "macos", "android"}
	out := []string{}
	for _, p := range in {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if !slices.Contains(valid, p) {
			return nil, "平台只能包含 web、windows、macos、android"
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, ""
}

func (s *Server) adminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+annCols+` FROM announcements a ORDER BY a.pinned DESC, a.created_at DESC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var a announcementRow
		if rows.Scan(&a.ID, &a.Title, &a.Summary, &a.Kind, &a.DisplayMode, &a.Blocks, &a.Platforms, &a.PlanIDs,
			&a.Pinned, &a.Dismissible, &a.Enabled, &a.StartsAt, &a.EndsAt, &a.CreatedAt, &a.UpdatedAt) == nil {
			out = append(out, a.jsonMap(true))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) adminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	var in announcementIn
	if !decode(w, r, &in) {
		return
	}
	title := ""
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if title == "" || len([]rune(title)) > 140 {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", "标题必填且不超过 140 字")
		return
	}
	kind := "promo"
	if in.Kind != nil && *in.Kind != "" {
		kind = strings.TrimSpace(*in.Kind)
	}
	if !slices.Contains([]string{"promo", "notice", "update", "maintenance"}, kind) {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", "类型无效")
		return
	}
	mode := "banner"
	if in.DisplayMode != nil && *in.DisplayMode != "" {
		mode = strings.TrimSpace(*in.DisplayMode)
	}
	if !slices.Contains([]string{"banner", "modal", "both"}, mode) {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", "展示方式只能是 banner、modal 或 both")
		return
	}
	blocksRaw := []byte("[]")
	if in.Blocks != nil {
		var msg string
		if blocksRaw, msg = validateBlocks(*in.Blocks); msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
	}
	var plats, plans []string
	if in.Platforms != nil {
		var msg string
		if plats, msg = cleanPlatforms(*in.Platforms); msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
	}
	if in.PlanIDs != nil {
		var msg string
		if plans, msg = cleanUUIDSlice(*in.PlanIDs, "planIds"); msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
	}
	startsAt, _, errMsg := parseOptTime(in.StartsAt)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", "开始时间："+errMsg)
		return
	}
	endsAt, _, errMsg := parseOptTime(in.EndsAt)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", "结束时间："+errMsg)
		return
	}
	summary := ""
	if in.Summary != nil {
		summary = strings.TrimSpace(*in.Summary)
	}
	pinned := in.Pinned != nil && *in.Pinned
	dismissible := in.Dismissible == nil || *in.Dismissible
	enabled := in.Enabled == nil || *in.Enabled
	var id string
	err := s.DB.QueryRow(r.Context(),
		`INSERT INTO announcements (title, summary, kind, display_mode, blocks, platforms, plan_ids, pinned, dismissible, enabled, starts_at, ends_at, created_by)
		 VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7::text[]::uuid[],$8,$9,$10,$11,$12,$13) RETURNING id::text`,
		title, summary, kind, mode, blocksRaw, nonNil(plats), nonNil(plans), pinned, dismissible, enabled, startsAt, endsAt, claimsOf(r).UserID).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存公告失败")
		return
	}
	s.audit(r, "announcement.create", "announcement", id, map[string]any{"title": title, "kind": kind})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) adminPatchAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "announcement.not_found", "公告不存在")
		return
	}
	var in announcementIn
	if !decode(w, r, &in) {
		return
	}
	st := &setter{}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || len([]rune(t)) > 140 {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", "标题必填且不超过 140 字")
			return
		}
		st.add("title", t, "")
	}
	if in.Summary != nil {
		st.add("summary", strings.TrimSpace(*in.Summary), "")
	}
	if in.Kind != nil {
		k := strings.TrimSpace(*in.Kind)
		if !slices.Contains([]string{"promo", "notice", "update", "maintenance"}, k) {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", "类型无效")
			return
		}
		st.add("kind", k, "")
	}
	if in.DisplayMode != nil {
		m := strings.TrimSpace(*in.DisplayMode)
		if !slices.Contains([]string{"banner", "modal", "both"}, m) {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", "展示方式无效")
			return
		}
		st.add("display_mode", m, "")
	}
	if in.Blocks != nil {
		raw, msg := validateBlocks(*in.Blocks)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
		st.add("blocks", raw, "::jsonb")
	}
	if in.Platforms != nil {
		plats, msg := cleanPlatforms(*in.Platforms)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
		st.add("platforms", plats, "")
	}
	if in.PlanIDs != nil {
		plans, msg := cleanUUIDSlice(*in.PlanIDs, "planIds")
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
			return
		}
		st.add("plan_ids", plans, "::text[]::uuid[]")
	}
	if in.Pinned != nil {
		st.add("pinned", *in.Pinned, "")
	}
	if in.Dismissible != nil {
		st.add("dismissible", *in.Dismissible, "")
	}
	if in.Enabled != nil {
		st.add("enabled", *in.Enabled, "")
	}
	if t, set, msg := parseOptTime(in.StartsAt); msg != "" {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
		return
	} else if set {
		if t == nil {
			st.null("starts_at")
		} else {
			st.add("starts_at", *t, "")
		}
	}
	if t, set, msg := parseOptTime(in.EndsAt); msg != "" {
		writeErr(w, http.StatusBadRequest, "announcement.invalid", msg)
		return
	} else if set {
		if t == nil {
			st.null("ends_at")
		} else {
			st.add("ends_at", *t, "")
		}
	}
	if len(st.sets) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	st.sets = append(st.sets, "updated_at=now()")
	tag, err := s.DB.Exec(r.Context(), `UPDATE announcements SET `+strings.Join(st.sets, ",")+` WHERE id=$`+itoa(len(st.args)+1), append(st.args, id)...)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "announcement.not_found", "公告不存在")
		return
	}
	s.audit(r, "announcement.update", "announcement", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "announcement.not_found", "公告不存在")
		return
	}
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM announcements WHERE id=$1`, id)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "announcement.not_found", "公告不存在")
		return
	}
	s.audit(r, "announcement.delete", "announcement", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
