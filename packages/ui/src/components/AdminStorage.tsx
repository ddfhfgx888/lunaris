// 管理后台 → 对象存储：配置本地磁盘 / Amazon S3 / Cloudflare R2 / 阿里云 OSS / 腾讯云 COS / MinIO / Backblaze B2 / 自定义 S3，支持在线连通性与读写权限测试、全集群热重载。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { Cloud, CheckCircle2, XCircle, RefreshCw } from 'lucide-react';
import { api } from '../lib/api';
import { Button } from './Button';
import { Field, FieldGrid, FormSection, Section, Select, StatusBadge, SwitchRow, TextInput, runAction, useData } from './AdminUi';

type StorageCfg = {
  provider: string;
  bucket: string;
  region: string;
  endpoint: string;
  accountId: string;
  accessKeyId: string;
  hasSecret: boolean;
  prefix: string;
  publicBaseUrl: string;
  forcePathStyle: boolean;
  presignRedirect: boolean;
  presignTtlSeconds: number;
  localFallback: boolean;
  source: 'db' | 'env' | 'default';
};

type ProviderMeta = {
  id: string;
  name: string;
  defaultRegion: string;
  pathStyleDefault: boolean;
  endpointHint: string;
};

type StorageResp = {
  config: StorageCfg;
  providers: ProviderMeta[];
};

const EMPTY_CFG: StorageCfg = {
  provider: 'local',
  bucket: '',
  region: '',
  endpoint: '',
  accountId: '',
  accessKeyId: '',
  hasSecret: false,
  prefix: '',
  publicBaseUrl: '',
  forcePathStyle: false,
  presignRedirect: false,
  presignTtlSeconds: 900,
  localFallback: true,
  source: 'default',
};

export function AdminStorage() {
  const { data, loading, err, reload } = useData<StorageResp>('/platform/storage');
  const [form, setForm] = useState<StorageCfg>(EMPTY_CFG);
  const [secret, setSecret] = useState('');
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; latencyMs?: number; error?: string; provider?: string } | null>(null);

  useEffect(() => {
    if (data?.config) {
      setForm(data.config);
      setSecret('');
    }
  }, [data]);

  const providers = data?.providers ?? [];
  const activeMeta = providers.find(p => p.id === form.provider);
  const isRemote = form.provider !== 'local';

  const patch = (p: Partial<StorageCfg>) => setForm(prev => ({ ...prev, ...p }));

  function onSelectProvider(nextId: string) {
    const meta = providers.find(p => p.id === nextId);
    setTestResult(null);
    patch({
      provider: nextId,
      region: meta?.defaultRegion ?? form.region,
      forcePathStyle: meta?.pathStyleDefault ?? false,
      endpoint: nextId === 'local' ? '' : form.endpoint,
    });
  }

  function buildPayload() {
    return {
      provider: form.provider,
      bucket: form.bucket.trim(),
      region: form.region.trim(),
      endpoint: form.endpoint.trim(),
      accountId: form.accountId.trim(),
      accessKeyId: form.accessKeyId.trim(),
      secretAccessKey: secret.trim(),
      prefix: form.prefix.trim(),
      publicBaseUrl: form.publicBaseUrl.trim(),
      forcePathStyle: form.forcePathStyle,
      presignRedirect: form.presignRedirect,
      presignTtlSeconds: Number(form.presignTtlSeconds) || 900,
      localFallback: form.localFallback,
    };
  }

  async function save() {
    setSaving(true);
    try {
      const ok = await runAction(
        () => api('/platform/storage', 'PUT', buildPayload()),
        tr('对象存储配置已保存并在集群中热重载'),
      );
      if (ok) {
        setSecret('');
        setTestResult(null);
        reload();
      }
    } finally {
      setSaving(false);
    }
  }

  async function testConn() {
    setTesting(true);
    setTestResult(null);
    try {
      const res = await api<{ ok: boolean; latencyMs: number; error?: string; provider: string }>('/platform/storage/test', 'POST', buildPayload());
      setTestResult(res);
    } catch (e) {
      setTestResult({ ok: false, error: e instanceof Error ? e.message : tr('测试请求失败') });
    } finally {
      setTesting(false);
    }
  }

  if (loading && !data) {
    return <Section title={tr('对象存储')}><p className="text-sm text-[var(--lx-text-2)]">{tr('正在加载对象存储配置…')}</p></Section>;
  }
  if (err && !data) {
    return <Section title={tr('对象存储')}><p className="text-sm text-[var(--lx-danger-text)]">{err}</p></Section>;
  }

  return (
    <div className="flex flex-col gap-5">
      <Section
        title={tr('对象存储引擎')}
        description={tr('统一承载图片生成、视频生成与客户端安装包分发。多集群部署时强烈建议启用 S3 / Cloudflare R2 / OSS / COS 共享存储，修改后将自动通过集群总线热重载。')}
      >
        <div className="flex flex-wrap items-center gap-2 mb-4 text-xs">
          <StatusBadge tone={isRemote ? 'info' : 'neutral'}>
            <Cloud size={12} className="inline mr-1" />
            {activeMeta?.name ?? form.provider}
          </StatusBadge>
          <StatusBadge tone="neutral">
            {form.source === 'db' ? tr('配置来源：管理后台（加密落库）') : form.source === 'env' ? tr('配置来源：环境变量') : tr('配置来源：默认本地磁盘')}
          </StatusBadge>
        </div>

        <FormSection title={tr('存储提供商')}>
          <FieldGrid>
            <Field label={tr('存储类型')} required>
              <Select
                value={form.provider}
                onChange={e => onSelectProvider(e.target.value)}
                options={providers.map(p => [p.id, p.name] as const)}
              />
            </Field>
            {isRemote && (
              <Field label={tr('存储桶名称 (Bucket)')} required>
                <TextInput value={form.bucket} onChange={e => patch({ bucket: e.target.value })} placeholder="lunaris-media" />
              </Field>
            )}
          </FieldGrid>

          {isRemote && (
            <>
              <FieldGrid>
                {form.provider === 'cloudflare_r2' && (
                  <Field label={tr('Cloudflare Account ID')} help={tr('填写后若 Endpoint 留空，将自动拼装为 https://<AccountID>.r2.cloudflarestorage.com')}>
                    <TextInput value={form.accountId} onChange={e => patch({ accountId: e.target.value })} placeholder="a1b2c3d4e5f6..." />
                  </Field>
                )}
                <Field label={tr('区域 (Region)')} help={form.provider === 'cloudflare_r2' ? tr('Cloudflare R2 固定使用 auto') : tr('例如 us-east-1 / cn-hangzhou / ap-guangzhou')}>
                  <TextInput value={form.region} onChange={e => patch({ region: e.target.value })} placeholder={activeMeta?.defaultRegion || 'us-east-1'} />
                </Field>
                <Field label={tr('S3 Endpoint')} help={activeMeta?.endpointHint ? tr('示例：{0}', activeMeta.endpointHint) : undefined}>
                  <TextInput value={form.endpoint} onChange={e => patch({ endpoint: e.target.value })} placeholder={activeMeta?.endpointHint || 'https://s3.amazonaws.com'} />
                </Field>
              </FieldGrid>

              <FieldGrid>
                <Field label={tr('Access Key ID')} required>
                  <TextInput value={form.accessKeyId} onChange={e => patch({ accessKeyId: e.target.value })} placeholder="AKIA..." autoComplete="off" />
                </Field>
                <Field
                  label={tr('Secret Access Key')}
                  required={!form.hasSecret}
                  help={form.hasSecret ? tr('已安全加密保存；留空表示保持原密钥不变') : tr('将使用服务器主密钥加密落库，绝不明文回传')}
                >
                  <TextInput type="password" value={secret} onChange={e => setSecret(e.target.value)} placeholder={form.hasSecret ? '••••••••••••••••' : tr('输入 Secret Access Key')} autoComplete="new-password" />
                </Field>
              </FieldGrid>

              <FieldGrid>
                <Field label={tr('对象路径前缀 (Prefix)')} help={tr('可选，例如 prod 或 lunaris，用于在共享桶中隔离目录')}>
                  <TextInput value={form.prefix} onChange={e => patch({ prefix: e.target.value })} placeholder="lunaris" />
                </Field>
                <Field label={tr('公开 CDN 域名 (可选)')} help={tr('例如 Cloudflare R2 绑定的 https://cdn.example.com；配合直链跳转可显著节省源站带宽')}>
                  <TextInput value={form.publicBaseUrl} onChange={e => patch({ publicBaseUrl: e.target.value })} placeholder="https://cdn.example.com" />
                </Field>
              </FieldGrid>

              <div className="flex flex-col gap-2 pt-1">
                <SwitchRow
                  label={tr('使用 Path-Style 寻址')}
                  help={tr('Cloudflare R2、MinIO、Backblaze B2 通常需要开启；Amazon S3、阿里云 OSS、腾讯云 COS 默认关闭（Virtual-Hosted）。')}
                  checked={form.forcePathStyle}
                  onChange={v => patch({ forcePathStyle: v })}
                />
                <SwitchRow
                  label={tr('启用 302 预签名 / CDN 直链分流')}
                  help={tr('开启后视频播放与安装包下载将直接 302 跳转至对象存储预签名地址或 CDN 域名，大幅降低 API 节点带宽压力。')}
                  checked={form.presignRedirect}
                  onChange={v => patch({ presignRedirect: v })}
                />
                <SwitchRow
                  label={tr('兼容读取本地历史文件 (Local Fallback)')}
                  help={tr('从本地磁盘迁移至对象存储期间强烈建议保持开启：远程桶中未找到旧文件时自动回退读取本地磁盘。')}
                  checked={form.localFallback}
                  onChange={v => patch({ localFallback: v })}
                />
              </div>
            </>
          )}
        </FormSection>

        {testResult && (
          <div className={`mt-4 rounded-xl border px-4 py-3 text-sm flex items-start gap-2.5 ${testResult.ok ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300'}`}>
            {testResult.ok ? <CheckCircle2 size={18} className="shrink-0 mt-0.5" /> : <XCircle size={18} className="shrink-0 mt-0.5" />}
            <div>
              <div className="font-medium">
                {testResult.ok
                  ? tr('连接与写入 / 读取 / 删除探针全部通过（耗时 {0} ms）', testResult.latencyMs ?? 0)
                  : tr('存储连通性测试失败')}
              </div>
              {testResult.error && <div className="text-xs opacity-90 mt-1 break-all">{testResult.error}</div>}
            </div>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2.5 mt-5">
          <Button variant="primary" disabled={saving} onClick={() => void save()}>
            {saving ? tr('正在保存…') : tr('保存并集群热重载')}
          </Button>
          <Button disabled={testing} onClick={() => void testConn()}>
            <RefreshCw size={14} className={testing ? 'animate-spin' : ''} />
            {testing ? tr('正在探测读写权限…') : tr('测试连接与读写权限')}
          </Button>
        </div>
      </Section>
    </div>
  );
}
