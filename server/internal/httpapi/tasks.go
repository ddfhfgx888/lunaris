package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

const (
	maxTasksPerUser   = 20
	maxTaskPrompt     = 4000
	maxTaskName       = 100
	maxTaskConcurrent = 3
	taskRunTimeout    = 15 * time.Minute
)

var allowedTaskTools = []string{"web_search"}

type taskRow struct {
	ID, UserID, OrgID, Name, Prompt, Model string
	Tools                                  []string
	Schedule                               Schedule
	Enabled                                bool
	LastRunAt, NextRunAt                   *time.Time
	LastStatus                             *string
	DeviceID                               *string
}

const taskCols = `id, user_id, org_id, name, prompt, model_slug, tools, schedule, enabled, last_run_at, next_run_at, last_status, device_id::text`

func scanTask(row pgx.Row) (*taskRow, error) {
	t := &taskRow{}
	var sc json.RawMessage
	if err := row.Scan(&t.ID, &t.UserID, &t.OrgID, &t.Name, &t.Prompt, &t.Model, &t.Tools, &sc, &t.Enabled, &t.LastRunAt, &t.NextRunAt, &t.LastStatus, &t.DeviceID); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(sc, &t.Schedule)
	if t.Tools == nil {
		t.Tools = []string{}
	}
	return t, nil
}

func (t *taskRow) json() map[string]any {
	return map[string]any{
		"id": t.ID, "name": t.Name, "prompt": t.Prompt, "model": t.Model, "schedule": t.Schedule, "tools": t.Tools,
		"enabled": t.Enabled, "lastRunAt": t.LastRunAt, "nextRunAt": t.NextRunAt, "lastStatus": t.LastStatus, "deviceId": t.DeviceID,
	}
}

// ---------- 模板 ----------

type taskTemplate struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Prompt         string   `json:"prompt"`
	Schedule       Schedule `json:"schedule"`
	Tools          []string `json:"tools"`
	NeedsConnector bool     `json:"needsConnector"` // 需要先在连接器里接入邮箱 / 日历等服务
}

func intp(i int) *int { return &i }

var taskTemplates = []taskTemplate{
	{
		ID: "daily-briefing", Name: "每日简报", Description: "工作日早晨搜索今日要闻，整理成一份简明的中文简报。",
		Prompt:   "请用 web_search 搜索今天的重要新闻，覆盖国内外时政、财经、科技三个方面。整理成一份简报：按主题分组，每条用一两句话概括事实，并标注来源 [编号]；最后用三句话总结今天最值得关注的趋势。只写有来源支持的内容，不要编造。",
		Schedule: Schedule{Kind: "weekdays", Time: "08:00", Tz: "Asia/Shanghai"},
		Tools:    []string{"web_search"},
	},
	{
		ID: "inbox-triage", Name: "收件箱整理", Description: "工作日早晨梳理未读邮件，按紧急程度分类并列出需要回复的事项。需要先接入邮箱连接器。",
		Prompt:   "注意：这个任务需要先在“连接器”里接入你的邮箱服务，否则我无法读取任何邮件。如果当前没有可用的邮箱工具，请直接说明“尚未接入邮箱连接器，无法整理收件箱”，不要编造邮件内容。如果可以读取邮件：请查看最近一天的未读邮件，按“需要今天回复”“需要本周处理”“仅供参考”三类整理，每封写明发件人、一句话摘要和建议的下一步；最后列出今天最该先处理的三件事。",
		Schedule: Schedule{Kind: "weekdays", Time: "08:00", Tz: "Asia/Shanghai"},
		Tools:    []string{}, NeedsConnector: true,
	},
	{
		ID: "meeting-prep", Name: "会议准备", Description: "工作日早晨查看今天的日程，为每场会议整理背景和待讨论问题。需要先接入日历连接器。",
		Prompt:   "注意：这个任务需要先在“连接器”里接入你的日历服务，否则我无法看到任何日程。如果当前没有可用的日历工具，请直接说明“尚未接入日历连接器，无法准备会议”，不要编造日程。如果可以读取日历：请列出今天的所有会议，对每场会议给出时间、参与者、可能的议题、需要提前准备的材料，以及三个值得在会上提出的问题；最后标出日程里冲突或过于紧凑的时段。",
		Schedule: Schedule{Kind: "weekdays", Time: "08:00", Tz: "Asia/Shanghai"},
		Tools:    []string{}, NeedsConnector: true,
	},
	{
		ID: "weekly-review", Name: "每周回顾", Description: "每周五下午回顾过去一周的大事，并给出下周的关注清单。",
		Prompt:   "请用 web_search 搜索过去一周的重要事件，分为“本周大事”“行业与科技动态”“值得跟进的话题”三部分，每条标注来源 [编号]。然后给出三个帮助我复盘这一周的反思问题，以及一份下周值得关注的事项清单。",
		Schedule: Schedule{Kind: "weekly", Time: "16:00", Dow: intp(5), Tz: "Asia/Shanghai"},
		Tools:    []string{"web_search"},
	},
	{
		ID: "content-ideas", Name: "内容灵感", Description: "每周一早晨搜索近期热门话题，提供可直接动笔的选题。",
		Prompt:   "请用 web_search 搜索近期大家讨论较多的热门话题，从中提出 5 个适合写成文章或短视频的选题。每个选题包含：标题建议、切入角度、三个要点和可参考的来源 [编号]。选题之间尽量不要重复，涵盖不同领域。",
		Schedule: Schedule{Kind: "weekly", Time: "09:00", Dow: intp(1), Tz: "Asia/Shanghai"},
		Tools:    []string{"web_search"},
	},
	{
		ID: "monitor-topic", Name: "主题监控", Description: "每天搜索你关心的主题，只汇报新的变化。使用前请把主题改成你自己的。",
		Prompt:   "监控主题：【请在这里填写你要关注的主题或关键词】。请用 web_search 搜索该主题最近一天内的新进展，列出新出现的消息，并标注来源 [编号] 和发布时间。如果没有明显的新进展，请直接说明“今天没有新的重要变化”，不要重复旧信息。",
		Schedule: Schedule{Kind: "daily", Time: "09:00", Tz: "Asia/Shanghai"},
		Tools:    []string{"web_search"},
	},
}

func (s *Server) taskTemplates(w http.ResponseWriter, _ *http.Request) {
	out := make([]taskTemplate, len(taskTemplates))
	for i, t := range taskTemplates {
		t.Name, t.Description, t.Prompt = i18n.For(w, t.Name), i18n.For(w, t.Description), i18n.For(w, t.Prompt)
		out[i] = t
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// ---------- CRUD ----------

type taskIn struct {
	Name     *string         `json:"name"`
	Prompt   *string         `json:"prompt"`
	Model    *string         `json:"model"`
	Schedule *Schedule       `json:"schedule"`
	Tools    *[]string       `json:"tools"`
	Enabled  *bool           `json:"enabled"`
	DeviceID json.RawMessage `json:"deviceId"` // 缺省 = 不改；null / "" = 解绑；UUID = 绑定远程主机
}

// parseOwnedDevice 解析可选的 deviceId JSON（缺省返回 set=false；null/"" 解绑；非空校验归属与未吊销）。
func (s *Server) parseOwnedDevice(ctx context.Context, uid string, raw json.RawMessage) (dev *string, set bool, status int, code, msg string) {
	if len(raw) == 0 {
		return nil, false, 0, "", ""
	}
	if string(raw) == "null" {
		return nil, true, 0, "", ""
	}
	var d string
	if json.Unmarshal(raw, &d) != nil {
		return nil, false, http.StatusBadRequest, "request.invalid", "deviceId 必须是字符串或 null"
	}
	d = strings.TrimSpace(d)
	if d == "" {
		return nil, true, 0, "", ""
	}
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE id::text=$1 AND user_id=$2 AND revoked_at IS NULL)`, d, uid).Scan(&ok)
	if !uuidRe.MatchString(d) || !ok {
		return nil, false, http.StatusNotFound, "device.not_found", "设备不存在或已解绑"
	}
	return &d, true, 0, "", ""
}

// validateTask 校验整条任务；checkModel 为 true 时还检查模型是否存在且当前用户可用。
func (s *Server) validateTask(ctx context.Context, t *taskRow, checkModel bool) (status int, code, msg string) {
	t.Name = strings.TrimSpace(t.Name)
	t.Prompt = strings.TrimSpace(t.Prompt)
	if t.Name == "" || utf8.RuneCountInString(t.Name) > maxTaskName {
		return http.StatusBadRequest, "task.invalid", "名称不能为空，且不超过 100 个字符"
	}
	if t.Prompt == "" || utf8.RuneCountInString(t.Prompt) > maxTaskPrompt {
		return http.StatusBadRequest, "task.invalid", "提示词不能为空，且不超过 4000 个字符"
	}
	sc, err := normalizeSchedule(t.Schedule)
	if err != nil {
		return http.StatusBadRequest, "task.invalid", "计划无效：" + err.Error()
	}
	t.Schedule = sc
	tools := []string{}
	for _, x := range t.Tools {
		if !slices.Contains(allowedTaskTools, x) {
			return http.StatusBadRequest, "task.invalid", "定时任务只支持 web_search 工具"
		}
		if !slices.Contains(tools, x) {
			tools = append(tools, x)
		}
	}
	t.Tools = tools
	if checkModel {
		var ok bool
		_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM models m WHERE m.slug=$1 AND m.enabled AND `+routeAnySQL+`)`, t.Model).Scan(&ok)
		if !ok {
			return http.StatusBadRequest, "task.invalid", "模型不存在或不可用"
		}
		if !s.modelAllowed(ctx, t.UserID, t.OrgID, t.Model) {
			return http.StatusForbidden, "model.not_in_plan", "当前套餐不包含该模型"
		}
	}
	return 0, "", ""
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+taskCols+` FROM scheduled_tasks WHERE user_id=$1 ORDER BY created_at`, claimsOf(r).UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if t, err := scanTask(rows); err == nil {
			out = append(out, t.json())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var in taskIn
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	g := s.planGate(r.Context(), c.UserID, c.OrgID)
	if !g.feature("scheduledTasks") {
		writeFeatureOff(w, "scheduledTasks")
		return
	}
	if g.planRow != nil && g.Limits.MaxScheduledTasks > 0 && s.countTasks(r.Context(), c.UserID, c.OrgID) >= g.Limits.MaxScheduledTasks {
		writeLimitReached(w, "maxScheduledTasks", g.Limits.MaxScheduledTasks)
		return
	}
	t := &taskRow{UserID: c.UserID, OrgID: c.OrgID, Enabled: true}
	if in.Name != nil {
		t.Name = *in.Name
	}
	if in.Prompt != nil {
		t.Prompt = *in.Prompt
	}
	if in.Model != nil {
		t.Model = *in.Model
	}
	if in.Schedule != nil {
		t.Schedule = *in.Schedule
	}
	if in.Tools != nil {
		t.Tools = *in.Tools
	}
	if in.Enabled != nil {
		t.Enabled = *in.Enabled
	}
	if dev, set, st, code, msg := s.parseOwnedDevice(r.Context(), c.UserID, in.DeviceID); st != 0 {
		writeErr(w, st, code, msg)
		return
	} else if set {
		t.DeviceID = dev
	}
	if st, code, msg := s.validateTask(r.Context(), t, true); st != 0 {
		writeErr(w, st, code, msg)
		return
	}
	var n int
	_ = s.DB.QueryRow(r.Context(), `SELECT count(*) FROM scheduled_tasks WHERE user_id=$1`, c.UserID).Scan(&n)
	if n >= maxTasksPerUser {
		writeErr(w, http.StatusBadRequest, "task.limit_reached", "每人最多创建 20 个定时任务")
		return
	}
	var next any
	if t.Enabled {
		next = nextRun(t.Schedule, time.Now())
	}
	sc, _ := json.Marshal(t.Schedule)
	row := s.DB.QueryRow(r.Context(),
		`INSERT INTO scheduled_tasks (user_id,org_id,name,prompt,model_slug,tools,schedule,enabled,next_run_at,device_id)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::uuid) RETURNING `+taskCols,
		t.UserID, t.OrgID, t.Name, t.Prompt, t.Model, t.Tools, sc, t.Enabled, next, t.DeviceID)
	created, err := scanTask(row)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "task.create", "task", created.ID, map[string]any{"name": created.Name, "model": created.Model, "schedule": created.Schedule, "enabled": created.Enabled})
	writeJSON(w, http.StatusCreated, created.json())
}

func (s *Server) ownedTask(r *http.Request) (*taskRow, error) {
	return scanTask(s.DB.QueryRow(r.Context(), `SELECT `+taskCols+` FROM scheduled_tasks WHERE id=$1 AND user_id=$2`, chi.URLParam(r, "id"), claimsOf(r).UserID))
}

func (s *Server) patchTask(w http.ResponseWriter, r *http.Request) {
	var in taskIn
	if !decode(w, r, &in) {
		return
	}
	t, err := s.ownedTask(r)
	if err != nil {
		writeErr(w, http.StatusNotFound, "task.not_found", "任务不存在")
		return
	}
	modelChanged := false
	if in.Name != nil {
		t.Name = *in.Name
	}
	if in.Prompt != nil {
		t.Prompt = *in.Prompt
	}
	if in.Model != nil {
		modelChanged = *in.Model != t.Model
		t.Model = *in.Model
	}
	if in.Schedule != nil {
		t.Schedule = *in.Schedule
	}
	if in.Tools != nil {
		t.Tools = *in.Tools
	}
	if in.Enabled != nil {
		t.Enabled = *in.Enabled
	}
	if dev, set, st, code, msg := s.parseOwnedDevice(r.Context(), t.UserID, in.DeviceID); st != 0 {
		writeErr(w, st, code, msg)
		return
	} else if set {
		t.DeviceID = dev
	}
	if st, code, msg := s.validateTask(r.Context(), t, modelChanged); st != 0 {
		writeErr(w, st, code, msg)
		return
	}
	var next any
	if t.Enabled {
		next = nextRun(t.Schedule, time.Now())
	}
	sc, _ := json.Marshal(t.Schedule)
	row := s.DB.QueryRow(r.Context(),
		`UPDATE scheduled_tasks SET name=$3, prompt=$4, model_slug=$5, tools=$6, schedule=$7, enabled=$8, next_run_at=$9, device_id=$10::uuid
		 WHERE id=$1 AND user_id=$2 RETURNING `+taskCols,
		t.ID, t.UserID, t.Name, t.Prompt, t.Model, t.Tools, sc, t.Enabled, next, t.DeviceID)
	updated, err := scanTask(row)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "task.update", "task", updated.ID, in)
	writeJSON(w, http.StatusOK, updated.json())
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM scheduled_tasks WHERE id=$1 AND user_id=$2`, id, claimsOf(r).UserID)
	if tag.RowsAffected() > 0 {
		s.audit(r, "task.delete", "task", id, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runTaskNow(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "scheduledTasks") {
		return
	}
	t, err := s.ownedTask(r)
	if err != nil {
		writeErr(w, http.StatusNotFound, "task.not_found", "任务不存在")
		return
	}
	var running bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM scheduled_runs WHERE task_id=$1 AND status='running')`, t.ID).Scan(&running)
	if running {
		writeErr(w, http.StatusConflict, "task.running", "这个任务正在运行")
		return
	}
	var runID string
	if err := s.DB.QueryRow(r.Context(), `INSERT INTO scheduled_runs (task_id) VALUES ($1) RETURNING id`, t.ID).Scan(&runID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.launchRun(context.WithoutCancel(r.Context()), t.ID, runID)
	s.audit(r, "task.run", "task", t.ID, map[string]any{"runId": runID})
	writeJSON(w, http.StatusAccepted, map[string]string{"runId": runID})
}

func (s *Server) listTaskRuns(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	var ok bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM scheduled_tasks WHERE id=$1 AND user_id=$2)`, id, uid).Scan(&ok)
	if !ok {
		writeErr(w, http.StatusNotFound, "task.not_found", "任务不存在")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, status, chat_id, started_at, finished_at, error FROM scheduled_runs WHERE task_id=$1 ORDER BY started_at DESC LIMIT 50`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var rid, status, errMsg string
		var chatID *string
		var started time.Time
		var finished *time.Time
		if rows.Scan(&rid, &status, &chatID, &started, &finished, &errMsg) == nil {
			out = append(out, map[string]any{"id": rid, "status": status, "chatId": chatID, "startedAt": started, "finishedAt": finished, "error": errMsg})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}
