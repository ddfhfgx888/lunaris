package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// failInterruptedRuns 把已失联或超时的运行标为失败（避免多副本启动时误杀兄弟节点仍在执行的任务）。
func (s *Server) failInterruptedRuns(ctx context.Context) {
	var peers int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM server_instances WHERE id <> $1 AND seen_at > now() - interval '90 seconds'`, s.instanceID).Scan(&peers)
	if peers > 0 {
		// 集群有其他健康节点时，仅清理超过 30 分钟的僵死任务
		_, _ = s.DB.Exec(ctx,
			`WITH r AS (UPDATE scheduled_runs SET status='error', error='执行超时中断', finished_at=now() WHERE status='running' AND started_at < now() - interval '30 minutes' RETURNING task_id)
			 UPDATE scheduled_tasks SET last_status='error', last_run_at=now() WHERE id IN (SELECT task_id FROM r)`)
		return
	}
	_, _ = s.DB.Exec(ctx,
		`WITH r AS (UPDATE scheduled_runs SET status='error', error='服务重启中断', finished_at=now() WHERE status='running' RETURNING task_id)
		 UPDATE scheduled_tasks SET last_status='error', last_run_at=now() WHERE id IN (SELECT task_id FROM r)`)
}

// runDueTasks 认领到点的任务并在后台执行，返回本次认领（并启动）的运行数。
// 认领是原子的：FOR UPDATE SKIP LOCKED 选出到点任务，同一事务里先把 next_run_at 推进到下一次并登记运行，多个实例不会重复执行。
func (s *Server) runDueTasks(ctx context.Context) int {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx,
		`SELECT `+taskCols+`, EXISTS(SELECT 1 FROM scheduled_runs r WHERE r.task_id=scheduled_tasks.id AND r.status='running')
		 FROM scheduled_tasks WHERE enabled AND next_run_at <= now() ORDER BY next_run_at LIMIT 10 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return 0
	}
	type due struct {
		t       *taskRow
		running bool
	}
	var list []due
	for rows.Next() {
		t := &taskRow{}
		var sc json.RawMessage
		var running bool
		if rows.Scan(&t.ID, &t.UserID, &t.OrgID, &t.Name, &t.Prompt, &t.Model, &t.Tools, &sc, &t.Enabled, &t.LastRunAt, &t.NextRunAt, &t.LastStatus, &t.DeviceID, &running) != nil {
			continue
		}
		_ = json.Unmarshal(sc, &t.Schedule)
		list = append(list, due{t, running})
	}
	rows.Close()

	now := time.Now()
	type launch struct{ taskID, runID string }
	var launches []launch
	for _, d := range list {
		var next any
		if n := nextRun(d.t.Schedule, now); !n.IsZero() {
			next = n
		}
		if _, err := tx.Exec(ctx, `UPDATE scheduled_tasks SET next_run_at=$2 WHERE id=$1`, d.t.ID, next); err != nil {
			return 0
		}
		if d.running { // 上一次还没跑完：本次跳过，避免重叠
			continue
		}
		var runID string
		if err := tx.QueryRow(ctx, `INSERT INTO scheduled_runs (task_id) VALUES ($1) RETURNING id`, d.t.ID).Scan(&runID); err != nil {
			return 0
		}
		launches = append(launches, launch{d.t.ID, runID})
	}
	if err := tx.Commit(ctx); err != nil {
		return 0
	}
	for _, l := range launches {
		s.launchRun(ctx, l.taskID, l.runID)
	}
	return len(launches)
}

// launchRun 在后台执行一次运行；全局并发受 taskSem 限制。
func (s *Server) launchRun(ctx context.Context, taskID, runID string) {
	s.taskWG.Add(1)
	go func() {
		defer s.taskWG.Done()
		s.taskSem <- struct{}{}
		defer func() { <-s.taskSem }()
		s.runTask(ctx, taskID, runID)
	}()
}

// runTask 执行任务并把结果写回 scheduled_runs 与 scheduled_tasks。
func (s *Server) runTask(ctx context.Context, taskID, runID string) {
	ctx, cancel := context.WithTimeout(ctx, taskRunTimeout)
	defer cancel()
	chatID, err := s.execTask(ctx, taskID, runID)
	status, msg := "ok", ""
	if err != nil {
		status, msg = "error", trunc(safeErrText(err), 500)
	}
	fin := context.WithoutCancel(ctx)
	_, _ = s.DB.Exec(fin, `UPDATE scheduled_runs SET status=$2, error=$3, chat_id=COALESCE($4::uuid, chat_id), finished_at=now() WHERE id=$1`, runID, status, msg, nullIfEmpty(chatID))
	_, _ = s.DB.Exec(fin, `UPDATE scheduled_tasks SET last_run_at=now(), last_status=$2 WHERE id=$1`, taskID, status)
}

// execTask 为任务新建一个对话，并复用 generate 生成回复（输出丢弃，结果落库在对话里）。
func (s *Server) execTask(ctx context.Context, taskID, runID string) (chatID string, err error) {
	t, err := scanTask(s.DB.QueryRow(ctx, `SELECT `+taskCols+` FROM scheduled_tasks WHERE id=$1`, taskID))
	if err != nil {
		return "", errors.New("任务已被删除")
	}
	var role string
	if s.DB.QueryRow(ctx, `SELECT platform_role FROM users WHERE id=$1 AND status='active'`, t.UserID).Scan(&role) != nil {
		return "", errors.New("账号不可用")
	}
	var member bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM org_members WHERE org_id=$1 AND user_id=$2 AND status='active')`, t.OrgID, t.UserID).Scan(&member)
	if !member {
		return "", errors.New("你已不在该组织中")
	}
	if err := s.DB.QueryRow(ctx, `INSERT INTO chats (org_id,user_id,title,device_id) VALUES ($1,$2,$3,$4::uuid) RETURNING id`, t.OrgID, t.UserID, t.Name, t.DeviceID).Scan(&chatID); err != nil {
		return "", err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE scheduled_runs SET chat_id=$2 WHERE id=$1`, runID, chatID)

	noArtifacts := false
	res, fail := s.generate(ctx, genReq{
		Claims:     &auth.Claims{UserID: t.UserID, OrgID: t.OrgID, PlatformRole: role},
		ChatID:     chatID,
		Background: true,
		In:         sendReq{Text: t.Prompt, Model: t.Model, Tools: t.Tools, Artifacts: &noArtifacts, DeviceID: deref(t.DeviceID)},
	}, func() emitter { return discardSink{} })
	if fail != nil {
		// 没有产生任何内容：删掉空对话，避免在列表里留下空壳
		_, _ = s.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM chats WHERE id=$1`, chatID)
		return "", errors.New(fail.Msg)
	}
	switch res.Status {
	case "done":
		return chatID, nil
	case "stopped":
		return chatID, errors.New("运行被中止")
	default:
		return chatID, errors.New(res.Err)
	}
}
