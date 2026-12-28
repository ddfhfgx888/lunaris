import { AdminProtection } from './AdminProtection';
// 管理后台 → 设置：注册与登录 / 邮件 / 对话与安全 / 计费口径。
// 规则：单独的开关点了立即生效；带输入框的表单要点“保存”。
import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import { Banner, confirmAction, Loaded, runAction, Section, SwitchRow, Tabs, useData } from './AdminUi';
import { Button } from './Button';
import { AuthSettingsCards } from './AdminAuth';
import { BillingSettingsCard } from './AdminBilling';
import { cx } from './ui';

type Cfg = Record<string, any>;
const REG = [
  ['open', tr('开放注册'), tr('任何人都可以注册并立即使用。')],
  ['approval', tr('注册后审核'), tr('注册后要由管理员在“用户”页通过，才能使用。')],
  ['invite_only', tr('仅限邀请'), tr('必须填写有效的邀请码。')],
  ['closed', tr('关闭注册'), tr('不接受新用户，已有用户不受影响。')],
] as const;

function Registration({ value, onSaved }: { value: string; onSaved: () => void }) {
  const [busy, setBusy] = useState('');
  const pick = async (v: string, label: string, help: string) => {
    if (v === value) return;
    if (v === 'open' && !(await confirmAction({ action: tr('开放注册'), target: label, effects: [help], danger: false }))) return;
    setBusy(v);
    if (await runAction(() => api('/platform/settings/registration', 'PUT', v), tr('注册方式已改为：{0}', label))) onSaved();
    setBusy('');
  };
  return (
    <div role="radiogroup" aria-label={tr('注册方式')} className="grid gap-3 sm:grid-cols-2 max-w-3xl">
      {REG.map(([v, label, help]) => (
        <button key={v} type="button" role="radio" aria-checked={v === value} disabled={!!busy} onClick={() => pick(v, label, help)}
          className={cx('text-left rounded-xl border px-4 py-3 transition-all duration-150', v === value ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_7%,var(--lx-surface))] shadow-[0_1px_3px_rgba(0,0,0,0.04)]' : 'border-[var(--lx-border)] bg-[var(--lx-bg)] hover:bg-[var(--lx-hover)]')}>
          <span className="flex items-center gap-2 text-sm font-semibold">
            <span aria-hidden className={cx('h-3.5 w-3.5 rounded-full border shrink-0', v === value ? 'border-[4.5px] border-[var(--lx-accent)]' : 'border-[var(--lx-border-strong)]')} />{label}
          </span>
          <span className="block text-xs text-[var(--lx-text-2)] mt-1 pl-[22px] leading-relaxed">{help}</span>
        </button>
      ))}
    </div>
  );
}

/** 立即生效的开关：[设置项, 字段, 名称, 说明]，缺省为开 */
const TOGGLES = [
  ['security', 'allowAutoApproval', tr('允许用户自动确认工具调用'), tr('关闭后，连接器的每次调用都要用户逐次确认。')],
  ['personalization', 'enabled', tr('允许个性化偏好'), tr('用户设置的语气、风格和自定义提示词会加入对话。')],
  ['identity_prompt', 'enabled', tr('告诉模型它是谁'), tr('对话开始前加入模型的名称与开发商。可在单个模型里覆盖。')],
  ['claude_nostream_after_tools', 'enabled', tr('Claude 在工具调用后改用非流式输出'), tr('避免部分转发渠道把模型的内部思考混进回复。代价是后续内容会一次性出现。')],
] as const;

export function SettingsAdmin() {
  const nav = useAdminNav();
  const [tab, setTab] = useSubPage(['signup', 'email', 'chat', 'billing', 'protection'] as const);
  const state = useData<Cfg>('/platform/settings');
  const toggle = async (key: string, field: string, v: boolean) => { if (await runAction(() => api(`/platform/settings/${key}`, 'PUT', { [field]: v }), tr('已保存'))) state.reload(); };
  return (
    <>
      <Banner
        tone="info"
        title={tr('风控与使用权限值已升级为独立一级菜单')}
        action={<Button size="sm" variant="primary" onClick={() => nav.goto('protection')}>{tr('前往风控与权限值')}</Button>}
      >
        {tr('可在左侧「风控与权限」菜单中查看并修改每位用户的风控分值、使用权限分值、隐式额度系数与加权打分模型。')}
      </Banner>
      <Tabs label={tr('设置分类')} value={tab === 'protection' ? 'signup' : tab} onChange={setTab} items={[{ id: 'signup', label: tr('注册与登录') }, { id: 'email', label: tr('邮件') }, { id: 'chat', label: tr('对话与安全') }, { id: 'billing', label: tr('计费') }]} />
      {tab === 'protection' && <AdminProtection/>}
      {tab === 'signup' && <>
        <Section title={tr('注册方式')}><Loaded state={state} lines={3}>{d => <Registration value={d.registration ?? 'closed'} onSaved={state.reload} />}</Loaded></Section>
        <AuthSettingsCards which="signin" />
      </>}
      {tab === 'email' && <AuthSettingsCards which="email" />}
      {tab === 'chat' && (
        <Section title={tr('对话与安全')} description={tr('开关点了立即对所有用户生效。')}>
          <Loaded state={state}>{d => (
            <div className="flex flex-col gap-3 max-w-3xl">
              {TOGGLES.map(([key, field, label, help]) => (
                <div key={key} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3">
                  <SwitchRow label={label} help={help} checked={d[key]?.[field] !== false} onChange={v => toggle(key, field, v)} />
                </div>
              ))}
            </div>
          )}</Loaded>
        </Section>
      )}
      {tab === 'billing' && <Loaded state={state}>{d => <BillingSettingsCard cfg={d.billing} onSaved={state.reload} />}</Loaded>}
    </>
  );
}
