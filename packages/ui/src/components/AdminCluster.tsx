// 管理后台 → 集群与异步队列：多节点拓扑、健康与负载状态、分布式异步任务队列（async_jobs）观测与重试。
import { tr } from '../i18n';
import { useState } from 'react';
import { RefreshCw, RotateCcw, Server, Play, XCircle } from 'lucide-react';
import { api } from '../lib/api';
import { Button } from './Button';
import { DataTable, FilterSelect, Section, StatRow, StatTile, StatusBadge, Toolbar, When, count, runAction, useData, type Column, type Tone } from './AdminUi';

type NodeRow = {
  id: string;
  hostname: string;
  role: string;
  clusterName: string;
  region: string;
  version: string;
  status: string;
  startedAt: string;
  seenAt: string;
  activeRequests: number;
  activeJobs: number;
  healthy: boolean;
  self: boolean;
};

type SandboxNodeRow = {
  id: string;
  name: string;
  endpoint: string;
  enabled: boolean;
  status: string;
  healthy: boolean;
  maxSandboxes: number;
  activeSandboxes: number;
  lastCheckedAt?: string | null;
  lastError?: string;
};

type ClusterStatus = {
  self: { instanceId: string; role: string; clusterName: string; region: string; version: string; storageProvider: string };
  summary: {
    totalNodes: number;
    healthyNodes: number;
    totalSandboxNodes?: number;
    healthySandboxNodes?: number;
    activeSandboxes?: number;
    totalSiteNodes?: number;
    healthySiteNodes?: number;
    queuedJobs: number;
    runningJobs: number;
    deadJobs: number;
    queuedGenJobs: number;
    runningGenJobs: number;
  };
  queueStats: Record<string, number>;
  nodes: NodeRow[];
  sandboxNodes?: SandboxNodeRow[];
};

type AsyncJob = {
  id: string;
  queue: string;
  kind: string;
  status: string;
  priority: number;
  attempts: number;
  maxAttempts: number;
  workerInstance?: string;
  lastError?: string;
  runAt: string;
  createdAt: string;
  finishedAt?: string | null;
};

const JOB_STATUS: Record<string, readonly [Tone, string]> = {
  queued: ['neutral', tr('排队中')],
  running: ['info', tr('执行中')],
  succeeded: ['success', tr('成功')],
  failed: ['warning', tr('失败重试')],
  dead: ['danger', tr('死信')],
  canceled: ['neutral', tr('已取消')],
};

export function AdminCluster() {
  const [queue, setQueue] = useState('');
  const [status, setStatus] = useState('');
  const cluster = useData<ClusterStatus>('/platform/cluster/status');
  const jobs = useData<{ data: AsyncJob[] }>(`/platform/cluster/jobs?limit=80${queue ? `&queue=${queue}` : ''}${status ? `&status=${status}` : ''}`);

  const s = cluster.data?.summary;

  async function retryJob(id: string) {
    if (await runAction(() => api(`/platform/cluster/jobs/${id}/retry`, 'POST'), tr('任务已重新入队'))) {
      jobs.reload();
      cluster.reload();
    }
  }

  async function cancelJob(id: string) {
    if (await runAction(() => api(`/platform/cluster/jobs/${id}/cancel`, 'POST'), tr('任务已取消'))) {
      jobs.reload();
      cluster.reload();
    }
  }

  async function triggerMaintenance() {
    if (await runAction(() => api('/platform/cluster/maintenance', 'POST'), tr('已派发集群清理与租约回收任务'))) {
      jobs.reload();
      cluster.reload();
    }
  }

  async function reconnectSandboxNode(id: string) {
    if (await runAction(() => api(`/platform/sandbox-nodes/${id}/test`, 'POST'), tr('已触发沙箱节点探测与重连'))) {
      cluster.reload();
    }
  }

  async function reconnectAllSandboxes() {
    if (await runAction(() => api('/platform/sandbox-nodes/reconnect', 'POST'), tr('已完成集群沙箱节点自动重连检查'))) {
      cluster.reload();
    }
  }

  const sandboxCols: Column<SandboxNodeRow>[] = [
    {
      key: 'name',
      header: tr('沙箱节点'),
      mobile: 'title',
      cell: n => (
        <div className="flex items-center gap-2">
          <Server size={14} className="text-[var(--lx-accent)] shrink-0" />
          <span className="font-medium">{n.name}</span>
          <StatusBadge tone="info">sandbox</StatusBadge>
        </div>
      ),
    },
    { key: 'ep', header: tr('接入地址'), hideBelow: 'lg', cell: n => <span className="font-mono text-xs">{n.endpoint}</span> },
    { key: 'cap', header: tr('容器负载'), cell: n => `${n.activeSandboxes} / ${n.maxSandboxes}` },
    { key: 'err', header: tr('最近状态'), hideBelow: 'lg', cell: n => <span className="block max-w-[220px] truncate text-xs text-[var(--lx-danger-text)]" title={n.lastError}>{n.lastError || tr('自动重连保活中')}</span> },
    { key: 'seen', header: tr('最近探测'), hideBelow: 'lg', cell: n => <When at={n.lastCheckedAt} /> },
    {
      key: 'status',
      header: tr('状态'),
      mobile: 'badge',
      cell: n => !n.enabled ? <StatusBadge>{tr('已停用')}</StatusBadge> : <StatusBadge tone={n.healthy ? 'success' : 'danger'}>{n.healthy ? tr('在线') : tr('离线（自动重连中）')}</StatusBadge>,
    },
    {
      key: 'act',
      header: tr('操作'),
      align: 'right',
      cell: n => (
        <Button size="sm" onClick={() => void reconnectSandboxNode(n.id)}>
          <RefreshCw size={12} />{tr('重连')}
        </Button>
      ),
    },
  ];

  const nodeCols: Column<NodeRow>[] = [
    {
      key: 'host',
      header: tr('节点'),
      mobile: 'title',
      cell: n => (
        <div className="flex items-center gap-2">
          <Server size={14} className="text-[var(--lx-text-3)] shrink-0" />
          <span className="font-medium">{n.hostname || n.id.slice(0, 8)}</span>
          {n.self && <StatusBadge tone="info">{tr('当前')}</StatusBadge>}
        </div>
      ),
    },
    { key: 'role', header: tr('角色'), cell: n => <StatusBadge tone={n.role === 'worker' ? 'warning' : 'neutral'}>{n.role}</StatusBadge> },
    { key: 'cluster', header: tr('集群 / 区域'), hideBelow: 'lg', cell: n => `${n.clusterName}${n.region ? ` · ${n.region}` : ''}` },
    { key: 'load', header: tr('在途请求 / 任务'), cell: n => `${n.activeRequests} req · ${n.activeJobs} jobs` },
    { key: 'seen', header: tr('最近心跳'), hideBelow: 'lg', cell: n => <When at={n.seenAt} /> },
    {
      key: 'status',
      header: tr('状态'),
      mobile: 'badge',
      cell: n => (
        <StatusBadge tone={n.healthy ? 'success' : n.status === 'draining' ? 'warning' : 'danger'}>
          {n.healthy ? tr('在线') : n.status === 'draining' ? tr('摘流中') : tr('失联')}
        </StatusBadge>
      ),
    },
  ];

  const jobCols: Column<AsyncJob>[] = [
    { key: 'kind', header: tr('任务类型'), mobile: 'title', cell: j => <span className="font-mono text-xs">{j.kind}</span> },
    { key: 'queue', header: tr('队列'), cell: j => <StatusBadge tone="neutral">{j.queue}</StatusBadge> },
    { key: 'att', header: tr('重试次数'), cell: j => `${j.attempts} / ${j.maxAttempts}` },
    { key: 'err', header: tr('最近错误'), hideBelow: 'lg', cell: j => <span className="block max-w-[260px] truncate text-xs text-[var(--lx-danger-text)]" title={j.lastError}>{j.lastError || '—'}</span> },
    { key: 'at', header: tr('创建时间'), hideBelow: 'lg', cell: j => <When at={j.createdAt} /> },
    {
      key: 'status',
      header: tr('状态'),
      mobile: 'badge',
      cell: j => {
        const [tone, label] = JOB_STATUS[j.status] ?? ['neutral', j.status];
        return <StatusBadge tone={tone}>{label}</StatusBadge>;
      },
    },
    {
      key: 'act',
      header: tr('操作'),
      align: 'right',
      cell: j => (
        <div className="flex items-center justify-end gap-1.5">
          {(j.status === 'dead' || j.status === 'failed' || j.status === 'canceled') && (
            <Button size="sm" onClick={() => void retryJob(j.id)}><RotateCcw size={12} />{tr('重试')}</Button>
          )}
          {j.status === 'queued' && (
            <Button size="sm" onClick={() => void cancelJob(j.id)}><XCircle size={12} />{tr('取消')}</Button>
          )}
        </div>
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-5">
      {s && (
        <StatRow>
          <StatTile label={tr('服务节点')} value={`${s.healthyNodes} / ${s.totalNodes}`} />
          <StatTile label={tr('沙箱计算节点')} value={`${s.healthySandboxNodes ?? 0} / ${s.totalSandboxNodes ?? 0}`} sub={tr('活跃容器 {0} 个', count(s.activeSandboxes ?? 0))} />
          <StatTile label={tr('分布式站点节点')} value={`${s.healthySiteNodes ?? 0} / ${s.totalSiteNodes ?? 0}`} />
          <StatTile label={tr('异步队列待处理')} value={count(s.queuedJobs)} unit={tr('个')} />
          <StatTile label={tr('死信任务')} value={count(s.deadJobs)} unit={tr('个')} tone={s.deadJobs > 0 ? 'danger' : undefined} />
        </StatRow>
      )}

      <Section
        title={tr('集群节点拓扑')}
        description={tr('所有 API 与独立 Worker 节点均通过 PostgreSQL 心跳、Advisory Lock 选主与 LISTEN/NOTIFY 事件总线自动协同；/api/v1/readyz 支持负载均衡自动健康检查与优雅摘流。')}
      >
        <div className="flex flex-wrap items-center gap-2 mb-3">
          <Button size="sm" onClick={() => { cluster.reload(); jobs.reload(); }}>
            <RefreshCw size={13} />{tr('刷新拓扑')}
          </Button>
          <Button size="sm" onClick={() => void triggerMaintenance()}>
            <Play size={13} />{tr('派发维护与租约回收')}
          </Button>
          <Button size="sm" onClick={() => void reconnectAllSandboxes()}>
            <RefreshCw size={13} />{tr('重连全部沙箱节点')}
          </Button>
          {cluster.data?.self && (
            <span className="text-xs text-[var(--lx-text-2)] ml-auto">
              {tr('存储引擎：{0} · 集群：{1}', cluster.data.self.storageProvider, cluster.data.self.clusterName)}
            </span>
          )}
        </div>
        <DataTable
          label={tr('集群节点')}
          columns={nodeCols}
          rows={cluster.data?.nodes ?? []}
          rowKey={n => n.id}
          loading={cluster.loading}
          error={cluster.err}
          onRetry={cluster.reload}
          empty={{ title: tr('暂无已登记的集群节点') }}
        />
      </Section>

      <Section
        title={tr('沙箱计算节点（集群成员 · 自动重连）')}
        description={tr('云端代码沙箱节点已纳入集群统一监控：检测到离线或连接抖动时每 30 秒自动执行指数退避重连，并在调用时自动故障转移到其他健康节点。')}
      >
        <DataTable
          label={tr('沙箱计算节点')}
          columns={sandboxCols}
          rows={cluster.data?.sandboxNodes ?? []}
          rowKey={n => n.id}
          loading={cluster.loading}
          error={cluster.err}
          onRetry={cluster.reload}
          empty={{ title: tr('暂未接入云端沙箱节点') }}
        />
      </Section>

      <Section flush title={tr('分布式异步任务队列 (async_jobs)')}>
        <Toolbar onReset={queue || status ? () => { setQueue(''); setStatus(''); } : undefined}>
          <FilterSelect
            label={tr('队列')}
            value={queue}
            onChange={setQueue}
            options={[['', tr('全部队列')], ['default', 'default'], ['media', 'media'], ['webhook', 'webhook'], ['maintenance', 'maintenance'], ['email', 'email']]}
          />
          <FilterSelect
            label={tr('状态')}
            value={status}
            onChange={setStatus}
            options={[['', tr('全部状态')], ...Object.entries(JOB_STATUS).map(([k, v]) => [k, v[1]] as const)]}
          />
        </Toolbar>
        <DataTable
          label={tr('异步任务')}
          columns={jobCols}
          rows={jobs.data?.data ?? []}
          rowKey={j => j.id}
          loading={jobs.loading}
          error={jobs.err}
          onRetry={jobs.reload}
          empty={{ title: tr('当前没有异步任务记录') }}
        />
      </Section>
    </div>
  );
}
