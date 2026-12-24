// 团队开通引导：名称与图标 → 套餐与席位 → 邀请成员 → 团队指令与第一个知识库 → 完成。
// 第 2 步之后都可以跳过；完成与否由服务端按实际数据判断，团队首页的清单可以随时回到某一步。
import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { ArrowLeft, Check, X } from 'lucide-react';
import { api, switchOrg } from '../lib/api';
import { showToast } from '../lib/copy';
import { billingOn } from '../lib/money';
import { teamErr, useApi, type SetupStep, type TeamBillingState, type TeamHomeData } from '../lib/team';
import { Button } from './Button';
import { day, PlanChooser, TeamRedeem } from './TeamBilling';
import { InviteForm, LockedNotice, SpaceIcon, panel } from './TeamUi';
import { IconButton, cx, fieldCls } from './ui';

type Step = 'create' | 'plan' | 'invite' | 'content' | 'done';
const EMOJI = ['🚀', '🎨', '📊', '🧪', '💡', '📚', '🛠️', '🌱'];
const area = cx(fieldCls, 'min-h-[88px] py-2 text-[14px]');

export function TeamSetup({ orgId, step: at, onClose, onCreated }: { orgId?: string; step?: SetupStep; onClose: () => void; /** 团队建好并切换过去之后，刷新空间列表 */ onCreated: () => Promise<void> | void }) {
  const [team, setTeam] = useState(orgId ?? '');
  const steps: [Step, string][] = [['create', tr('团队')], ...(billingOn() ? [['plan', tr('套餐与席位')] as [Step, string]] : []), ['invite', tr('邀请成员')], ['content', tr('指令与知识库')], ['done', tr('完成')]];
  const [step, setStep] = useState<Step>(!orgId ? 'create' : at === 'plan' && billingOn() ? 'plan' : at === 'instructions' || at === 'knowledge' ? 'content' : 'invite');
  const idx = steps.findIndex(s => s[0] === step);
  const next = () => setStep(steps[Math.min(idx + 1, steps.length - 1)][0]);
  const scroller = useRef<HTMLDivElement>(null);
  const [locked, setLocked] = useState(false);
  useEffect(() => {
    scroller.current?.scrollTo({ top: 0 });
    if (step === 'invite' || step === 'content') api<TeamBillingState>('/team/billing').then(b => setLocked(b.locked)).catch(() => {});
  }, [step]);

  async function skip(ids: SetupStep[]) {
    try {
      const h = await api<TeamHomeData>('/team/home');
      const skipped = new Set(h.setup.steps.filter(s => s.skipped).map(s => s.id));
      ids.forEach(i => skipped.add(i));
      await api('/team/setup', 'PATCH', { skipped: [...skipped] });
    } catch { /* 跳过只影响清单，失败不挡住流程 */ }
    next();
  }

  return (
    <div className="h-full flex flex-col bg-[var(--lx-bg)]">
      <header className="flex items-center gap-2 px-3 h-[56px] shrink-0 border-b border-[var(--lx-border)] lx-safe-top">
        {idx > 1 && step !== 'done' ? <IconButton label={tr('上一步')} onClick={() => setStep(steps[idx - 1][0])}><ArrowLeft size={18} /></IconButton> : <span className="w-9" />}
        <ol className="flex-1 min-w-0 flex items-center justify-center gap-2 list-none m-0 p-0 text-[13px]" aria-label={tr('开通步骤')}>
          {steps.map(([id, label], i) => (
            <li key={id} aria-current={i === idx ? 'step' : undefined} className={cx('flex items-center gap-1.5 whitespace-nowrap', i === idx ? 'font-medium' : 'text-[var(--lx-text-3)]')}>
              <span className={cx('grid place-items-center h-5 w-5 rounded-full text-[11px] lx-num', i <= idx ? 'bg-[var(--lx-accent)] text-[var(--lx-accent-fg)]' : 'bg-[var(--lx-hover)]')}>{i < idx ? <Check size={12} /> : i + 1}</span>
              <span className={cx(i === idx ? '' : 'max-md:hidden')}>{label}</span>
              {i < steps.length - 1 && <span aria-hidden className="w-6 max-md:w-3 h-px bg-[var(--lx-border-strong)]" />}
            </li>
          ))}
        </ol>
        <IconButton label={tr('稍后继续')} onClick={onClose}><X size={18} /></IconButton>
      </header>
      <div ref={scroller} className="flex-1 min-h-0 overflow-y-auto overscroll-contain">
        <main className="mx-auto w-full max-w-[640px] px-5 pt-10 max-md:pt-6 pb-16 lx-safe-bottom">
          {step === 'create' && <CreateStep onDone={async id => { await switchOrg(id); setTeam(id); await onCreated(); next(); }} />}
          {step === 'plan' && <PlanStep teamId={team} onNext={next} onChanged={onCreated} />}
          {step === 'invite' && (
            <StepShell title={tr('邀请成员')} hint={tr('对方确认后才会加入。也可以先跳过，之后随时邀请。')} onNext={next} onSkip={() => skip(['invite'])}>{locked ? <LockedNotice canManage onOpen={() => setStep('plan')} /> : <InviteForm />}</StepShell>
          )}
          {step === 'content' && <ContentStep locked={locked} onPlan={() => setStep('plan')} onNext={next} onSkip={() => skip(['instructions', 'knowledge'])} />}
          {step === 'done' && <DoneStep onClose={onClose} />}
        </main>
      </div>
    </div>
  );
}

function StepShell({ title, hint, children, onNext, onSkip, nextText, busy }: { title: string; hint?: string; children: React.ReactNode; onNext: () => void; onSkip?: () => void; nextText?: string; busy?: boolean }) {
  return (
    <section>
      <h1 className="lx-serif text-[30px] max-sm:text-[26px] leading-tight font-medium m-0">{title}</h1>
      {hint && <p className="m-0 mt-2 text-[14.5px] text-[var(--lx-text-2)]">{hint}</p>}
      <div className="mt-7">{children}</div>
      <div className="mt-8 flex items-center justify-end gap-2">
        {onSkip && <Button variant="ghost" onClick={onSkip}>{tr('跳过')}</Button>}
        <Button variant="primary" onClick={onNext} disabled={busy}>{nextText ?? tr('下一步')}</Button>
      </div>
    </section>
  );
}

function CreateStep({ onDone }: { onDone: (id: string) => Promise<void> }) {
  const [name, setName] = useState('');
  const [icon, setIcon] = useState('');
  const [desc, setDesc] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const made = useRef(''); // 已建好但切换失败时，重试不会再建一个
  async function submit(e: React.FormEvent) {
    e.preventDefault(); setBusy(true); setErr('');
    try {
      if (!made.current) made.current = (await api<{ id: string }>('/orgs', 'POST', { name: name.trim(), icon, description: desc.trim() })).id;
      await onDone(made.current);
    } catch (x) { setErr(teamErr(x, tr('创建失败'))); setBusy(false); }
  }
  return (
    <form onSubmit={submit}>
      <h1 className="lx-serif text-[30px] max-sm:text-[26px] leading-tight font-medium m-0">{tr('创建团队')}</h1>
      <p className="m-0 mt-2 text-[14.5px] text-[var(--lx-text-2)]">{tr('和同事共享对话、项目、助手与知识库。你的个人空间保持不变，团队看不到里面的内容。')}</p>
      <div className="mt-7 flex flex-col gap-5">
        <div className="flex items-end gap-3">
          <SpaceIcon name={name || tr('团')} icon={icon} size={44} />
          <label className="flex-1 min-w-0 flex flex-col gap-1.5 text-[14px] font-medium">{tr('团队名称')}<input autoFocus required maxLength={60} className={fieldCls} value={name} onChange={e => setName(e.target.value)} placeholder={tr('例如：产品研发组')} /></label>
        </div>
        <fieldset className="border-0 p-0 m-0">
          <legend className="text-[14px] font-medium mb-1.5 p-0">{tr('图标')}</legend>
          <IconPicker name={name} value={icon} onChange={setIcon} />
        </fieldset>
        <label className="flex flex-col gap-1.5 text-[14px] font-medium">{tr('团队是做什么的（可选）')}<textarea className={cx(area, 'font-normal')} maxLength={300} value={desc} onChange={e => setDesc(e.target.value)} placeholder={tr('会显示在邀请和团队首页上')} /></label>
      </div>
      {err && <div role="alert" className="mt-4 text-[13.5px] text-[var(--lx-danger)]">{err}</div>}
      <div className="mt-8 flex justify-end"><Button type="submit" variant="primary" disabled={busy || !name.trim()}>{busy ? tr('创建中…') : tr('创建团队')}</Button></div>
    </form>
  );
}

export function IconPicker({ name, value, onChange }: { name: string; value: string; onChange: (v: string) => void }) {
  const letter = Array.from(name.trim() || tr('团'))[0];
  return (
    <div className="flex flex-wrap items-center gap-1.5" role="radiogroup" aria-label={tr('图标')}>
      {['', ...EMOJI].map(e => (
        <button key={e || 'letter'} type="button" role="radio" aria-checked={value === e} aria-label={e || tr('使用名称首字')} onClick={() => onChange(e)}
          className={cx('grid place-items-center h-10 w-10 rounded-lg border text-[18px]', value === e ? 'border-[var(--lx-accent)] shadow-[0_0_0_1px_var(--lx-accent)]' : 'border-[var(--lx-border)] hover:bg-[var(--lx-hover)]')}>{e || <span className="text-[15px] font-semibold">{letter}</span>}</button>
      ))}
      <input aria-label={tr('自定义图标')} placeholder={tr('自定义')} className={cx(fieldCls, '!w-24 text-center')} value={EMOJI.includes(value) ? '' : value} onChange={e => onChange(Array.from(e.target.value.trim()).slice(0, 2).join(''))} />
    </div>
  );
}

function PlanStep({ teamId, onNext, onChanged }: { teamId: string; onNext: () => void; onChanged: () => Promise<void> | void }) {
  const { data: b, err, reload } = useApi<TeamBillingState>('/team/billing');
  const code = useRef<HTMLInputElement>(null);
  const done = () => { void reload(); void onChanged(); };
  const active = !!b?.period;
  return (
    <StepShell title={tr('套餐与席位')} hint={tr('套餐属于团队，不影响你的个人套餐。每位成员加入时占用一个席位。')} onNext={onNext} nextText={active ? tr('下一步') : tr('稍后开通，先继续')}>
      {err && <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div>}
      {b && active && (
        <div className={cx(panel, 'p-4 mb-5 flex items-center gap-3')} role="status">
          <Check size={18} className="text-[var(--lx-success)] shrink-0" />
          <div className="text-[14px]"><span className="font-medium">{b.plan?.name}</span>{tr('，{0} 个席位，有效期至 {1}', b.seats.total, day(b.period!.paidThrough))}</div>
        </div>
      )}
      {b?.canManage && (!active || b.period!.free) && (
        <div className="flex flex-col gap-6">
          <PlanChooser action="new" billing={b} teamId={teamId} onDone={done} onRedeem={() => code.current?.focus()} />
          <div><h2 className="text-[15px] font-semibold m-0 mb-2">{tr('有兑换码？')}</h2><TeamRedeem teamId={teamId} onDone={done} inputRef={code} /></div>
        </div>
      )}
    </StepShell>
  );
}

function ContentStep({ locked, onPlan, onNext, onSkip }: { locked: boolean; onPlan: () => void; onNext: () => void; onSkip: () => void }) {
  const org = useApi<{ settings?: { systemPrompt?: string } }>('/console/org');
  const home = useApi<TeamHomeData>('/team/home');
  const [text, setText] = useState('');
  const [kb, setKb] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const saved = org.data?.settings?.systemPrompt ?? '';
  useEffect(() => setText(saved), [saved]);
  const hasKb = (home.data?.counts.knowledge ?? 0) > 0;
  async function save() {
    setBusy(true); setErr('');
    try {
      if (text.trim() !== saved) await api('/console/org', 'PATCH', { settings: { systemPrompt: text.trim() } });
      if (kb.trim()) { await api('/team/kbs', 'POST', { name: kb.trim() }); showToast(tr('知识库已建好，可以在“知识库”里上传资料')); }
      onNext();
    } catch (e) { setErr(teamErr(e)); setBusy(false); }
  }
  return (
    <StepShell title={tr('指令与知识库')} hint={tr('让团队里的回答更贴合你们的工作方式。')} onNext={save} onSkip={onSkip} busy={busy}>
      <div className="flex flex-col gap-6">
        {locked && <LockedNotice canManage onOpen={onPlan} />}
        <label className="flex flex-col gap-1.5 text-[14px] font-medium">{tr('团队指令')}
          <span className="text-[13px] font-normal text-[var(--lx-text-2)]">{tr('会加到团队里每个人的每次对话中，个人空间不受影响。')}</span>
          <textarea className={cx(area, 'min-h-[120px] font-normal')} maxLength={4000} value={text} onChange={e => setText(e.target.value)} placeholder={tr('例如：回答用简体中文，先给结论再给理由；涉及客户资料时提醒脱敏。')} />
        </label>
        {hasKb ? <p className="m-0 text-[14px] text-[var(--lx-text-2)]">{tr('团队已有 {0} 个知识库，可以在“知识库”里继续上传资料。', home.data!.counts.knowledge)}</p> : !locked && (
          <label className="flex flex-col gap-1.5 text-[14px] font-medium">{tr('第一个知识库')}
            <span className="text-[13px] font-normal text-[var(--lx-text-2)]">{tr('起个名字，建好后上传资料，成员对话时就能引用。')}</span>
            <input className={fieldCls} maxLength={60} value={kb} onChange={e => setKb(e.target.value)} placeholder={tr('例如：员工手册')} />
          </label>
        )}
        {err && <div role="alert" className="text-[13.5px] text-[var(--lx-danger)]">{err}</div>}
      </div>
    </StepShell>
  );
}

function DoneStep({ onClose }: { onClose: () => void }) {
  const { data } = useApi<TeamHomeData>('/team/home');
  const left = data?.setup.steps.filter(s => !s.done) ?? [];
  return (
    <section className="text-center pt-6">
      <span className="inline-grid place-items-center h-14 w-14 rounded-full bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)]"><Check size={28} /></span>
      <h1 className="lx-serif text-[30px] max-sm:text-[26px] font-medium m-0 mt-4">{tr('「{0}」可以用了', data?.name ?? tr('团队'))}</h1>
      <p className="mx-auto mt-2 mb-0 max-w-[440px] text-[14.5px] text-[var(--lx-text-2)]">{left.length ? tr('还有 {0} 件事没做，团队首页的清单里可以随时继续。', left.length) : tr('都准备好了。对话默认只有自己能看到，点“共享给团队”后同事才能看到。')}</p>
      <div className="mt-7"><Button variant="primary" onClick={onClose}>{tr('进入团队')}</Button></div>
    </section>
  );
}
