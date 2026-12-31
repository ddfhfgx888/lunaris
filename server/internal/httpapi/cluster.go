package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

const (
	clusterEventChannel   = "lunaris_cluster_events"
	leaderLockMaintenance = int64(748291001)
	leaderLockSync        = int64(748291002)
	leaderLockTasks       = int64(748291003)
	asyncJobLeaseTTL      = 2 * time.Minute
	generationLeaseTTL    = 3 * time.Minute
)

// clusterEvent is broadcast across all cluster nodes via PostgreSQL LISTEN/NOTIFY.
type clusterEvent struct {
	Type   string `json:"type"`
	Queue  string `json:"queue,omitempty"`
	ID     string `json:"id,omitempty"`
	Origin string `json:"origin,omitempty"`
}

// BeginDrain marks this node as draining so /api/v1/readyz immediately returns 503 to
// load balancers (Nginx/HAProxy/K8s) while in-flight SSE streams and jobs finish gracefully.
func (s *Server) BeginDrain() {
	s.draining.Store(true)
	if s.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.DB.Exec(ctx, `UPDATE server_instances SET status='draining', seen_at=now() WHERE id=$1`, s.instanceID)
	}
}

func (s *Server) nodeRole() string {
	role := strings.ToLower(strings.TrimSpace(s.NodeRole))
	if role == "" {
		role = strings.ToLower(strings.TrimSpace(os.Getenv("LUNARIS_NODE_ROLE")))
	}
	switch role {
	case "api", "worker", "all":
		return role
	default:
		return "all"
	}
}

func (s *Server) clusterName() string {
	if c := strings.TrimSpace(s.ClusterName); c != "" {
		return c
	}
	if c := strings.TrimSpace(os.Getenv("LUNARIS_CLUSTER_NAME")); c != "" {
		return c
	}
	return "default"
}

func (s *Server) nodeRegion() string {
	if r := strings.TrimSpace(s.NodeRegion); r != "" {
		return r
	}
	return strings.TrimSpace(os.Getenv("LUNARIS_REGION"))
}

// healthzHandler is the load-balancer / Kubernetes liveness probe.
func (s *Server) healthzHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"instanceId": s.instanceID,
		"role":       s.nodeRole(),
		"cluster":    s.clusterName(),
		"region":     s.nodeRegion(),
		"version":    s.Version,
	})
}

// readyzHandler is the load-balancer / Kubernetes readiness probe.
// Returns 503 immediately while draining or when PostgreSQL is unreachable.
func (s *Server) readyzHandler(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":     "draining",
			"instanceId": s.instanceID,
			"ready":      false,
		})
		return
	}
	if s.DB == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "setup",
			"instanceId": s.instanceID,
			"ready":      true,
		})
		return
	}
	start := time.Now()
	pctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.DB.Ping(pctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":     "db_unreachable",
			"instanceId": s.instanceID,
			"ready":      false,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ready",
		"ready":           true,
		"instanceId":      s.instanceID,
		"role":            s.nodeRole(),
		"cluster":         s.clusterName(),
		"region":          s.nodeRegion(),
		"version":         s.Version,
		"dbLatencyMs":     time.Since(start).Milliseconds(),
		"storageProvider": s.storageManager().Provider(),
		"activeRequests":  s.activeReqs.Load(),
		"activeJobs":      s.activeJobs.Load(),
	})
}

func (s *Server) trackRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.activeReqs.Add(1)
		defer s.activeReqs.Add(-1)
		next.ServeHTTP(w, r)
	})
}

// withLeaderLock acquires a PostgreSQL transaction-scoped or session-scoped advisory lock
// so only one node across a multi-replica cluster executes singleton cron sweeps.
func (s *Server) withLeaderLock(ctx context.Context, lockKey int64, fn func(context.Context)) bool {
	if s.DB == nil {
		return false
	}
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return false
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil || !locked {
		return false
	}
	defer func() {
		uCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = conn.Exec(uCtx, `SELECT pg_advisory_unlock($1)`, lockKey)
	}()
	fn(ctx)
	return true
}

// publishClusterEvent broadcasts a lightweight coordination signal to all nodes via pg NOTIFY.
func (s *Server) publishClusterEvent(ctx context.Context, ev clusterEvent) {
	if s.DB == nil {
		return
	}
	ev.Origin = s.instanceID
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, _ = s.DB.Exec(pctx, `SELECT pg_notify($1, $2)`, clusterEventChannel, string(raw))
}

// runClusterBus listens on PostgreSQL LISTEN/NOTIFY and dispatches cross-node wakeups
// (instant job/generation claims, cross-node generation cancellation, and storage hot-reloads).
func (s *Server) runClusterBus(ctx context.Context) {
	if s.DB == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.listenOnce(ctx)
		if err != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func (s *Server) listenOnce(ctx context.Context) error {
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+clusterEventChannel); err != nil {
		return err
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var ev clusterEvent
		if json.Unmarshal([]byte(n.Payload), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "storage.reloaded":
			if ev.Origin != s.instanceID {
				s.reloadStorageFromDB(ctx)
			}
		case "gen.cancel":
			if ev.ID != "" {
				if cf, ok := s.genCancels.Load(ev.ID); ok {
					cf.(context.CancelFunc)()
				}
			}
		case "job.enqueued":
			s.signalAsyncWake()
		case "gen.enqueued":
			s.signalGenWake()
		}
	}
}

func (s *Server) signalAsyncWake() {
	if s.asyncWake == nil {
		return
	}
	select {
	case s.asyncWake <- struct{}{}:
	default:
	}
}

func (s *Server) signalGenWake() {
	if s.genWake == nil {
		return
	}
	select {
	case s.genWake <- struct{}{}:
	default:
	}
}

// ---------- 分布式异步任务队列 (async_jobs) ----------

type AsyncJobInput struct {
	Queue          string
	Kind           string
	Payload        any
	Priority       int
	MaxAttempts    int
	IdempotencyKey string
	RunAt          time.Time
}

type AsyncJob struct {
	ID             string          `json:"id"`
	Queue          string          `json:"queue"`
	Kind           string          `json:"kind"`
	Payload        json.RawMessage `json:"payload"`
	Status         string          `json:"status"`
	Priority       int             `json:"priority"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"maxAttempts"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
	RunAt          time.Time       `json:"runAt"`
	LeaseUntil     *time.Time      `json:"leaseUntil,omitempty"`
	WorkerInstance string          `json:"workerInstance,omitempty"`
	LastError      string          `json:"lastError,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	StartedAt      *time.Time      `json:"startedAt,omitempty"`
	FinishedAt     *time.Time      `json:"finishedAt,omitempty"`
}

// EnqueueAsyncJob inserts a durable asynchronous job into PostgreSQL and notifies all workers.
func (s *Server) EnqueueAsyncJob(ctx context.Context, in AsyncJobInput) (string, error) {
	if s.DB == nil {
		return "", errors.New("database not configured")
	}
	queue := strings.TrimSpace(in.Queue)
	if queue == "" {
		queue = "default"
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		return "", errors.New("async job kind is required")
	}
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 5
	}
	runAt := in.RunAt
	if runAt.IsZero() {
		runAt = time.Now()
	}
	payloadRaw := []byte("{}")
	if in.Payload != nil {
		b, err := json.Marshal(in.Payload)
		if err != nil {
			return "", err
		}
		payloadRaw = b
	}
	var idem any
	if k := strings.TrimSpace(in.IdempotencyKey); k != "" {
		idem = k
	}
	var id string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO async_jobs (queue, kind, payload, priority, max_attempts, idempotency_key, run_at)
		VALUES ($1, $2, $3::jsonb, $4, $5, $6, $7)
		ON CONFLICT (idempotency_key) WHERE idempotency_key IS NOT NULL AND idempotency_key <> ''
		DO UPDATE SET idempotency_key = async_jobs.idempotency_key
		RETURNING id::text`,
		queue, kind, string(payloadRaw), in.Priority, maxAtt, idem, runAt,
	).Scan(&id)
	if err != nil {
		return "", err
	}
	s.publishClusterEvent(ctx, clusterEvent{Type: "job.enqueued", Queue: queue, ID: id})
	s.signalAsyncWake()
	return id, nil
}

// claimNextAsyncJob atomically claims one ready job using SELECT ... FOR UPDATE SKIP LOCKED.
func (s *Server) claimNextAsyncJob(ctx context.Context, queues []string) (*AsyncJob, error) {
	if s.DB == nil {
		return nil, nil
	}
	if len(queues) == 0 {
		queues = []string{"default", "media", "webhook", "maintenance", "email"}
	}
	var j AsyncJob
	var idem, worker *string
	err := s.DB.QueryRow(ctx, `
		WITH next_job AS (
			SELECT id FROM async_jobs
			WHERE status = 'queued' AND run_at <= now() AND queue = ANY($1::text[])
			ORDER BY priority DESC, run_at ASC, created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE async_jobs a
		SET status = 'running',
		    attempts = a.attempts + 1,
		    worker_instance = $2,
		    started_at = COALESCE(a.started_at, now()),
		    lease_until = now() + make_interval(secs => $3)
		FROM next_job
		WHERE a.id = next_job.id
		RETURNING a.id::text, a.queue, a.kind, a.payload, a.status, a.priority, a.attempts, a.max_attempts,
		          a.idempotency_key, a.run_at, a.lease_until, a.worker_instance, a.last_error, a.created_at, a.started_at`,
		queues, s.instanceID, int(asyncJobLeaseTTL.Seconds()),
	).Scan(
		&j.ID, &j.Queue, &j.Kind, &j.Payload, &j.Status, &j.Priority, &j.Attempts, &j.MaxAttempts,
		&idem, &j.RunAt, &j.LeaseUntil, &worker, &j.LastError, &j.CreatedAt, &j.StartedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if idem != nil {
		j.IdempotencyKey = *idem
	}
	if worker != nil {
		j.WorkerInstance = *worker
	}
	return &j, nil
}

// recoverExpiredAsyncJobs re-queues jobs whose worker crashed or lease expired.
func (s *Server) recoverExpiredAsyncJobs(ctx context.Context) int64 {
	if s.DB == nil {
		return 0
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE async_jobs
		SET status = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'queued' END,
		    last_error = CASE WHEN last_error = '' THEN 'worker lease expired' ELSE last_error END,
		    lease_until = NULL,
		    worker_instance = NULL,
		    run_at = now() + interval '5 seconds',
		    finished_at = CASE WHEN attempts >= max_attempts THEN now() ELSE NULL END
		WHERE status = 'running' AND lease_until IS NOT NULL AND lease_until < now()`)
	if err != nil {
		return 0
	}
	return tag.RowsAffected()
}

func (s *Server) executeAsyncJob(ctx context.Context, j *AsyncJob) {
	s.activeJobs.Add(1)
	defer s.activeJobs.Add(-1)

	// 后台租约续期：避免耗时超过 2 分钟的任务被其他 Worker 误回收导致并发重跑
	renewDone := make(chan struct{})
	go func() {
		tk := time.NewTicker(45 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-renewDone:
				return
			case <-ctx.Done():
				return
			case <-tk.C:
				_, _ = s.DB.Exec(context.WithoutCancel(ctx),
					`UPDATE async_jobs SET lease_until = now() + interval '2 minutes' WHERE id=$1 AND status='running' AND worker_instance=$2`,
					j.ID, s.instanceID)
			}
		}
	}()

	res, err := s.dispatchAsyncJob(ctx, j)
	close(renewDone)
	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err == nil {
		var resRaw any
		if res != nil {
			if b, mErr := json.Marshal(res); mErr == nil {
				resRaw = string(b)
			}
		}
		_, _ = s.DB.Exec(finCtx, `
			UPDATE async_jobs SET status='succeeded', result=$2::jsonb, last_error='', lease_until=NULL, finished_at=now() WHERE id=$1`,
			j.ID, resRaw)
		return
	}

	errMsg := trunc(err.Error(), 500)
	if j.Attempts >= j.MaxAttempts {
		_, _ = s.DB.Exec(finCtx, `
			UPDATE async_jobs SET status='dead', last_error=$2, lease_until=NULL, finished_at=now() WHERE id=$1`,
			j.ID, errMsg)
		return
	}
	backoff := time.Duration(1<<min(j.Attempts, 7)) * 5 * time.Second
	if backoff > 10*time.Minute {
		backoff = 10 * time.Minute
	}
	_, _ = s.DB.Exec(finCtx, `
		UPDATE async_jobs SET status='queued', last_error=$2, lease_until=NULL, worker_instance=NULL, run_at=now() + make_interval(secs => $3) WHERE id=$1`,
		j.ID, errMsg, int(backoff.Seconds()))
}

func (s *Server) dispatchAsyncJob(ctx context.Context, j *AsyncJob) (any, error) {
	switch j.Kind {
	case "storage.delete_prefix":
		var p struct {
			Prefix string `json:"prefix"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil || p.Prefix == "" {
			return nil, errors.New("missing prefix")
		}
		if err := s.storageManager().DeletePrefix(ctx, p.Prefix); err != nil {
			return nil, err
		}
		return map[string]any{"deletedPrefix": p.Prefix}, nil

	case "generation.dispatch":
		var p struct {
			GenerationID string `json:"generationId"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil || p.GenerationID == "" {
			return nil, errors.New("missing generationId")
		}
		s.claimAndRunGeneration(ctx, p.GenerationID)
		return map[string]any{"generationId": p.GenerationID}, nil

	case "webhook.deliver":
		var p struct {
			URL     string            `json:"url"`
			Method  string            `json:"method"`
			Headers map[string]string `json:"headers"`
			Body    json.RawMessage   `json:"body"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil || p.URL == "" {
			return nil, errors.New("missing webhook url")
		}
		method := p.Method
		if method == "" {
			method = http.MethodPost
		}
		req, err := http.NewRequestWithContext(ctx, method, p.URL, strings.NewReader(string(p.Body)))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range p.Headers {
			req.Header.Set(k, v)
		}
		resp, err := netguard.Client(15*time.Second, s.AllowPrivateNet).Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("webhook status %d", resp.StatusCode)
		}
		return map[string]any{"status": resp.StatusCode}, nil

	case "email.send":
		var p struct {
			Kind    string `json:"kind"`
			To      string `json:"to"`
			Subject string `json:"subject"`
			Text    string `json:"text"`
			HTML    string `json:"html"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil || strings.TrimSpace(p.To) == "" || strings.TrimSpace(p.Subject) == "" {
			return nil, errors.New("missing email recipient or subject")
		}
		kind := p.Kind
		if kind == "" {
			kind = "async"
		}
		s.enqueueMail(kind, mailerMessage{To: p.To, Subject: p.Subject, Text: p.Text, HTML: p.HTML})
		return map[string]any{"queued": true, "to": p.To}, nil

	case "maintenance.cleanup":
		s.failInterruptedReplies(ctx)
		s.sweepSandboxes(ctx)
		s.sweepVideos(ctx)
		recovered := s.recoverExpiredAsyncJobs(ctx)
		return map[string]any{"recoveredJobs": recovered}, nil

	default:
		return nil, fmt.Errorf("unknown async job kind: %s", j.Kind)
	}
}

// runAsyncWorkerLoop runs a concurrent pool of distributed async job workers.
func (s *Server) runAsyncWorkerLoop(ctx context.Context, queues []string, concurrency int) {
	if s.DB == nil {
		return
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	sem := make(chan struct{}, concurrency)
	poll := time.NewTicker(3 * time.Second)
	defer poll.Stop()
	reap := time.NewTicker(30 * time.Second)
	defer reap.Stop()

	drain := func() {
		for {
			if ctx.Err() != nil || s.draining.Load() {
				return
			}
			select {
			case sem <- struct{}{}:
			default:
				return
			}
			job, err := s.claimNextAsyncJob(ctx, queues)
			if err != nil || job == nil {
				<-sem
				return
			}
			s.syncWG.Add(1)
			go func(j *AsyncJob) {
				defer s.syncWG.Done()
				defer func() { <-sem }()
				s.executeAsyncJob(ctx, j)
			}(job)
		}
	}

	drain()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.asyncWake:
			drain()
		case <-poll.C:
			drain()
		case <-reap.C:
			s.recoverExpiredAsyncJobs(ctx)
			drain()
		}
	}
}

// runDistributedGenerationLoop lets dedicated worker nodes or healthy API nodes claim queued
// or orphaned image/video generation jobs safely across a multi-replica cluster.
func (s *Server) runDistributedGenerationLoop(ctx context.Context) {
	if s.DB == nil {
		return
	}
	poll := time.NewTicker(4 * time.Second)
	defer poll.Stop()

	claimBatch := func() {
		for i := 0; i < 4; i++ {
			if ctx.Err() != nil || s.draining.Load() {
				return
			}
			var gid string
			err := s.DB.QueryRow(ctx, `
				WITH cand AS (
					SELECT id FROM generations
					WHERE (status = 'queued' AND (lease_until IS NULL OR lease_until < now()))
					   OR (status = 'running' AND kind = 'video' AND upstream_task_id IS NOT NULL AND lease_until IS NOT NULL AND lease_until < now())
					ORDER BY created_at ASC
					LIMIT 1
					FOR UPDATE SKIP LOCKED
				)
				UPDATE generations g
				SET worker_instance = $1, lease_until = now() + make_interval(secs => $2)
				FROM cand
				WHERE g.id = cand.id
				RETURNING g.id::text`,
				s.instanceID, int(generationLeaseTTL.Seconds()),
			).Scan(&gid)
			if err != nil || gid == "" {
				return
			}
			s.spawnGeneration(gid)
		}
	}

	claimBatch()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.genWake:
			claimBatch()
		case <-poll.C:
			claimBatch()
		}
	}
}

func (s *Server) claimAndRunGeneration(ctx context.Context, id string) {
	if s.DB == nil {
		return
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE generations
		SET worker_instance = $2, lease_until = now() + make_interval(secs => $3)
		WHERE id = $1 AND status IN ('queued', 'running') AND (lease_until IS NULL OR lease_until < now() OR worker_instance = $2)`,
		id, s.instanceID, int(generationLeaseTTL.Seconds()))
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	s.spawnGeneration(id)
}

func (s *Server) renewGenerationLease(id string) {
	if s.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.DB.Exec(ctx, `UPDATE generations SET lease_until = now() + make_interval(secs => $2) WHERE id=$1 AND worker_instance=$3`,
		id, int(generationLeaseTTL.Seconds()), s.instanceID)
}

// ---------- 管理后台：集群拓扑与异步任务队列观测接口 ----------

func (s *Server) getClusterStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type nodeRow struct {
		ID             string    `json:"id"`
		Hostname       string    `json:"hostname"`
		Role           string    `json:"role"`
		ClusterName    string    `json:"clusterName"`
		Region         string    `json:"region"`
		Version        string    `json:"version"`
		Status         string    `json:"status"`
		StartedAt      time.Time `json:"startedAt"`
		SeenAt         time.Time `json:"seenAt"`
		ActiveRequests int       `json:"activeRequests"`
		ActiveJobs     int       `json:"activeJobs"`
		Healthy        bool      `json:"healthy"`
		Self           bool      `json:"self"`
	}
	nodes := []nodeRow{}
	if rows, err := s.DB.Query(ctx, `
		SELECT id, hostname, role, cluster_name, region, version, status, started_at, seen_at, active_requests, active_jobs
		FROM server_instances
		ORDER BY seen_at DESC
		LIMIT 100`); err == nil {
		defer rows.Close()
		cutoff := time.Now().Add(-instanceDeadAfter)
		for rows.Next() {
			var n nodeRow
			if rows.Scan(&n.ID, &n.Hostname, &n.Role, &n.ClusterName, &n.Region, &n.Version, &n.Status, &n.StartedAt, &n.SeenAt, &n.ActiveRequests, &n.ActiveJobs) == nil {
				n.Healthy = n.SeenAt.After(cutoff) && n.Status != "draining"
				n.Self = n.ID == s.instanceID
				nodes = append(nodes, n)
			}
		}
	}

	queueStats := map[string]int64{"queued": 0, "running": 0, "succeeded": 0, "failed": 0, "dead": 0, "canceled": 0}
	if rows, err := s.DB.Query(ctx, `SELECT status, count(*) FROM async_jobs GROUP BY status`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var st string
			var cnt int64
			if rows.Scan(&st, &cnt) == nil {
				queueStats[st] = cnt
			}
		}
	}

	var genQueued, genRunning int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='queued'), count(*) FILTER (WHERE status='running') FROM generations`).Scan(&genQueued, &genRunning)

	healthyCount := 0
	for _, n := range nodes {
		if n.Healthy {
			healthyCount++
		}
	}

	// 纳入集群拓扑的沙箱计算节点（支持断线自动重连）
	type sandboxNodeClusterRow struct {
		ID              string     `json:"id"`
		Name            string     `json:"name"`
		Endpoint        string     `json:"endpoint"`
		Enabled         bool       `json:"enabled"`
		Status          string     `json:"status"`
		Healthy         bool       `json:"healthy"`
		MaxSandboxes    int        `json:"maxSandboxes"`
		ActiveSandboxes int        `json:"activeSandboxes"`
		LastCheckedAt   *time.Time `json:"lastCheckedAt"`
		LastError       string     `json:"lastError"`
	}
	sandboxNodes := []sandboxNodeClusterRow{}
	healthySandbox := 0
	totalActiveSandboxes := 0
	if rows, err := s.DB.Query(ctx, `
		SELECT n.id::text, n.name, n.endpoint, n.enabled, n.status, n.max_sandboxes,
		       (SELECT count(*) FROM sandboxes x WHERE x.node_id=n.id AND x.status<>'removed')::int,
		       n.last_checked_at, COALESCE(n.last_error,'')
		FROM sandbox_nodes n
		ORDER BY n.enabled DESC, n.created_at ASC`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var sn sandboxNodeClusterRow
			if rows.Scan(&sn.ID, &sn.Name, &sn.Endpoint, &sn.Enabled, &sn.Status, &sn.MaxSandboxes, &sn.ActiveSandboxes, &sn.LastCheckedAt, &sn.LastError) == nil {
				sn.Healthy = sn.Enabled && sn.Status == "ok"
				if sn.Healthy {
					healthySandbox++
				}
				totalActiveSandboxes += sn.ActiveSandboxes
				sandboxNodes = append(sandboxNodes, sn)
			}
		}
	}

	// 纳入集群拓扑的分布式站点托管节点
	var totalSiteNodes, healthySiteNodes int
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE enabled AND status='healthy') FROM site_nodes`).Scan(&totalSiteNodes, &healthySiteNodes)

	writeJSON(w, http.StatusOK, map[string]any{
		"self": map[string]any{
			"instanceId":      s.instanceID,
			"role":            s.nodeRole(),
			"clusterName":     s.clusterName(),
			"region":          s.nodeRegion(),
			"version":         s.Version,
			"storageProvider": s.storageManager().Provider(),
		},
		"summary": map[string]any{
			"totalNodes":          len(nodes),
			"healthyNodes":        healthyCount,
			"totalSandboxNodes":   len(sandboxNodes),
			"healthySandboxNodes": healthySandbox,
			"activeSandboxes":     totalActiveSandboxes,
			"totalSiteNodes":      totalSiteNodes,
			"healthySiteNodes":    healthySiteNodes,
			"queuedJobs":          queueStats["queued"],
			"runningJobs":         queueStats["running"],
			"deadJobs":            queueStats["dead"],
			"queuedGenJobs":       genQueued,
			"runningGenJobs":      genRunning,
		},
		"queueStats":   queueStats,
		"nodes":        nodes,
		"sandboxNodes": sandboxNodes,
	})
}

func (s *Server) listClusterJobs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("queue"))
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.DB.Query(ctx, `
		SELECT id::text, queue, kind, payload, status, priority, attempts, max_attempts,
		       COALESCE(idempotency_key,''), run_at, lease_until, COALESCE(worker_instance,''),
		       last_error, result, created_at, started_at, finished_at
		FROM async_jobs
		WHERE ($1 = '' OR queue = $1) AND ($2 = '' OR status = $2)
		ORDER BY created_at DESC
		LIMIT $3`, q, st, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取异步队列失败")
		return
	}
	defer rows.Close()
	out := []AsyncJob{}
	for rows.Next() {
		var j AsyncJob
		if rows.Scan(&j.ID, &j.Queue, &j.Kind, &j.Payload, &j.Status, &j.Priority, &j.Attempts, &j.MaxAttempts,
			&j.IdempotencyKey, &j.RunAt, &j.LeaseUntil, &j.WorkerInstance, &j.LastError, &j.Result, &j.CreatedAt, &j.StartedAt, &j.FinishedAt) == nil {
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) retryClusterJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "无效的任务 ID")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `
		UPDATE async_jobs
		SET status='queued', attempts=0, last_error='', lease_until=NULL, worker_instance=NULL, run_at=now(), finished_at=NULL
		WHERE id=$1 AND status IN ('failed','dead','canceled')`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重试任务失败")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "任务不存在或当前状态不支持重试")
		return
	}
	s.publishClusterEvent(r.Context(), clusterEvent{Type: "job.enqueued", ID: id})
	s.signalAsyncWake()
	s.audit(r, "cluster.job_retry", "async_job", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) cancelClusterJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "无效的任务 ID")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `
		UPDATE async_jobs SET status='canceled', lease_until=NULL, finished_at=now()
		WHERE id=$1 AND status='queued'`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "取消任务失败")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "任务不存在或已开始执行")
		return
	}
	s.audit(r, "cluster.job_cancel", "async_job", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) enqueueClusterMaintenance(w http.ResponseWriter, r *http.Request) {
	id, err := s.EnqueueAsyncJob(r.Context(), AsyncJobInput{
		Queue: "maintenance",
		Kind:  "maintenance.cleanup",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "入队维护任务失败")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "queued"})
}

// RunWorkerMode starts a standalone async worker runtime (used by cmd/worker) without serving user API traffic.
func (s *Server) RunWorkerMode(ctx context.Context, queues []string, concurrency int) {
	s.initStorage(ctx)
	s.instanceBeat(ctx)
	s.syncWG.Add(3)
	go func() { defer s.syncWG.Done(); s.keepInstanceAlive(ctx) }()
	go func() { defer s.syncWG.Done(); s.runClusterBus(ctx) }()
	go func() { defer s.syncWG.Done(); s.runDistributedGenerationLoop(ctx) }()

	// Leader-elected cluster maintenance loop
	s.syncWG.Add(1)
	go func() {
		defer s.syncWG.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		tt := time.NewTicker(30 * time.Second)
		defer tt.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.withLeaderLock(ctx, leaderLockMaintenance, func(lctx context.Context) {
					s.failInterruptedReplies(lctx)
					s.sweepSandboxes(lctx)
					s.sweepVideos(lctx)
					s.processInviteRewards(lctx)
					s.reconcilePayments(lctx)
					s.sweepIntegrations(lctx)
					s.notifyRelease(lctx)
					s.notifyRenewals(lctx)
					s.notifyOffice(lctx)
					s.runOperator(lctx, false, false)
				})
			case <-tt.C:
				s.withLeaderLock(ctx, leaderLockTasks, func(lctx context.Context) {
					s.runDueTasks(lctx)
				})
			}
		}
	}()

	s.runAsyncWorkerLoop(ctx, queues, concurrency)
	s.genWG.Wait()
	s.taskWG.Wait()
	s.syncWG.Wait()
}

// NewWorkerServer constructs a Server configured for standalone worker execution (cmd/worker).
func NewWorkerServer(d Deps) *Server {
	if d.NodeRole == "" {
		d.NodeRole = "worker"
	}
	s, _, _ := buildServer(d)
	return s
}

// NewHealthHandler returns an HTTP handler exposing only /healthz and /readyz for standalone worker nodes.
func (s *Server) NewHealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.healthzHandler)
	mux.HandleFunc("/readyz", s.readyzHandler)
	mux.HandleFunc("/api/v1/healthz", s.healthzHandler)
	mux.HandleFunc("/api/v1/readyz", s.readyzHandler)
	return mux
}
