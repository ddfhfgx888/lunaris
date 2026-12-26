package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

type releaseState struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Label   string `json:"label"`
	State   string `json:"state"`
	Checked int64  `json:"checked"`
}

var revisionID = regexp.MustCompile(`^([0-9a-f]{40}|sha256:[0-9a-f]{64})$`)

func readReleaseState(dir string) releaseState {
	var st releaseState
	if dir == "" {
		return releaseState{State: "disabled"}
	}
	raw, e := os.ReadFile(filepath.Join(dir, "status.json"))
	if e != nil || json.Unmarshal(raw, &st) != nil || time.Since(time.Unix(st.Checked, 0)) > 2*time.Hour {
		return releaseState{State: "offline"}
	}
	if st.State == "available" && (!revisionID.MatchString(st.Latest) || st.Current == st.Latest) {
		return releaseState{State: "failed"}
	}
	if _, e := os.Stat(filepath.Join(dir, "request")); e == nil {
		st.State = "queued"
	}
	return st
}
func (s *Server) updates(w http.ResponseWriter, r *http.Request) {
	dir := os.Getenv("LUNARIS_UPDATE_DIR")
	st := readReleaseState(dir)
	if r.Method == "POST" {
		var in struct {
			Latest string `json:"latest"`
		}
		if !decode(w, r, &in) {
			return
		}
		if st.State != "available" || in.Latest != st.Latest {
			writeErr(w, 409, "update.stale", "版本已变化，请重新检查")
			return
		}
		f, e := os.CreateTemp(dir, ".request-*")
		if e != nil {
			writeErr(w, 503, "update.offline", "无法写入升级队列")
			return
		}
		defer os.Remove(f.Name())
		_, e = f.WriteString(st.Latest)
		if f.Close() != nil || e != nil || os.Link(f.Name(), filepath.Join(dir, "request")) != nil {
			writeErr(w, 409, "update.busy", "已有任务或无法写入")
			return
		}
		s.audit(r, "update.request", "release", st.Latest, nil)
		st.State = "queued"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, st)
}
func (s *Server) notifyRelease(ctx context.Context) {
	st := readReleaseState(os.Getenv("LUNARIS_UPDATE_DIR"))
	if st.State != "available" || !s.emailEnabled(ctx) {
		return
	}
	var p protection
	if !s.loadSetting(ctx, protectionKey, &p) || !p.Notices {
		return
	}
	rows, err := s.DB.Query(ctx, "SELECT id,email,platform_role FROM users WHERE platform_role IN ('admin','ops') AND status='active' AND email_verified_at IS NOT NULL")
	if err != nil {
		return
	}
	var recipients []string
	for rows.Next() {
		var mail, id, role string
		if rows.Scan(&id, &mail, &role) == nil && (role == "admin" || slices.Contains(p.Grants[id], "updates")) {
			recipients = append(recipients, mail)
		}
	}
	rows.Close()
	if len(recipients) == 0 || rows.Err() != nil {
		return
	}
	tag, err := s.DB.Exec(ctx, `INSERT INTO settings(key,value) VALUES ('update.notified',to_jsonb($1::text)) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value WHERE settings.value IS DISTINCT FROM EXCLUDED.value`, st.Latest)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	for _, mail := range recipients {
		s.enqueueMail("release", mailerMessage{To: mail, Subject: "Lunaris · 有可用更新", Text: "新版本 " + st.Label + " 已就绪。请在平台管理的系统状态中核对版本并安排升级。"})
	}
}
