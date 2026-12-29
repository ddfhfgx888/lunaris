package httpapi

import (
	"context"
	"os"
	"time"
)

// 后端被强行结束或断电后，正在生成的回答没有机会收尾，会一直显示“思考中”。
// 每个进程定期登记心跳，回答记下由哪个进程生成；进程不在了就把它的回答标记为失败，用户可以重新生成。
// 多个后端共用一个数据库时，别的进程仍在生成的回答不受影响。

const (
	instanceBeatEvery = 15 * time.Second
	instanceDeadAfter = 90 * time.Second // 错过多次心跳才算不在了，避免数据库短暂不可用时误判
	interruptedText   = "服务器中途重启，回答没有完成，请重新生成"
)

// instanceBeat 登记本进程仍在运行，并上报节点角色、集群名、区域、状态与实时负载。
func (s *Server) instanceBeat(ctx context.Context) {
	if s.DB == nil {
		return
	}
	host, _ := os.Hostname()
	status := "ready"
	if s.draining.Load() {
		status = "draining"
	}
	_, _ = s.DB.Exec(ctx, `
		INSERT INTO server_instances (id, hostname, role, cluster_name, region, version, status, active_requests, active_jobs, seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (id) DO UPDATE SET
			hostname = EXCLUDED.hostname,
			role = EXCLUDED.role,
			cluster_name = EXCLUDED.cluster_name,
			region = EXCLUDED.region,
			version = EXCLUDED.version,
			status = EXCLUDED.status,
			active_requests = EXCLUDED.active_requests,
			active_jobs = EXCLUDED.active_jobs,
			seen_at = now()`,
		s.instanceID, host, s.nodeRole(), s.clusterName(), s.nodeRegion(), s.Version, status, int(s.activeReqs.Load()), int(s.activeJobs.Load()),
	)
}

// keepInstanceAlive 定期登记心跳；正常退出时撤掉登记，下次启动就能立刻收尾。
func (s *Server) keepInstanceAlive(ctx context.Context) {
	t := time.NewTicker(instanceBeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = s.DB.Exec(bg, `DELETE FROM server_instances WHERE id=$1`, s.instanceID)
			return
		case <-t.C:
			s.instanceBeat(ctx)
		}
	}
}

// failInterruptedReplies 把已经没有进程在处理的回答标记为失败，返回条数。
// 升级前开始的回答没有记录进程：超过一小时仍未结束的才处理。
func (s *Server) failInterruptedReplies(ctx context.Context) int64 {
	tag, err := s.DB.Exec(ctx, `
		UPDATE messages m SET status='error', content=jsonb_set(m.content, '{error}', to_jsonb($2::text))
		WHERE m.status='streaming' AND CASE WHEN m.gen_instance IS NULL THEN m.created_at < now() - interval '1 hour'
			ELSE NOT EXISTS (SELECT 1 FROM server_instances i WHERE i.id=m.gen_instance AND i.seen_at > now() - make_interval(secs => $1)) END`,
		instanceDeadAfter.Seconds(), interruptedText)
	if err != nil {
		return 0
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM server_instances WHERE seen_at < now() - interval '1 day'`)
	return tag.RowsAffected()
}
