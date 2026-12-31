import { tr } from '../i18n';
import { useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { GenerationInline, type Generation } from './Gallery';
import { AlertTriangle, BookmarkCheck, Check, FileCode2, Globe, Image as ImageIcon, ChevronRight, RotateCcw, Wrench } from 'lucide-react';
import { splitArtifacts, type Artifact } from '../lib/artifacts';
import type { Msg } from '../lib/tree';
import { api, getHost } from '../lib/api';
import { safeHttpUrl } from '../lib/safeUrl';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { Button } from './Button';
import { Markdown } from './Markdown';
import { effortLabel } from './Composer';
import { useSmoothText } from '../lib/smoothStream';
import { LinkCardView } from './VideoCards';
import { FileCard } from './FileCard';
import { ThinkingIndicator, ThinkingLabel, ThinkingMark } from './ThinkingIndicator';
import { cx } from './ui';

const toolLabel: Record<string, string> = {
  web_search: tr('联网搜索'), knowledge_search: tr('检索知识库'), web_fetch: tr('读取网页'), memory_save: tr('保存记忆'), code_run: tr('运行代码'), sandbox_exec: tr('沙箱命令'),
  sandbox_write_file: tr('写入沙箱文件'), sandbox_read_file: tr('读取沙箱文件'), load_skill: tr('加载技能'), generate_image: tr('生成图片'), read_skill_file: tr('读取技能文件'),
  skill_list: tr('查看技能列表'), skill_install: tr('安装技能'), skill_toggle: tr('切换技能状态'),
  task_list: tr('查看定时任务'), task_create: tr('创建定时任务'), task_manage: tr('管理定时任务'),
  remote_list_devices: tr('查看远程主机'), remote_call: tr('调用远程主机'),
  media_link: tr('解析链接'), video_inspect: tr('查看视频片段'), sandbox_export_file: tr('交付文件'),
  spawn_thread: tr('派出子线程'), list_threads: tr('查看子线程列表'), thread_result: tr('读取子线程结果'), request_decision: tr('请求用户决定'), save_to_library: tr('保存到文件库'),
};

function nameOf(s: { name: string; label?: string }) {
  if (toolLabel[s.name]) return toolLabel[s.name];
  if (s.label) return s.label;
  const m = /^mcp__(.+?)__(.+)$/.exec(s.name);
  if (m) return `${m[1]} · ${m[2]}`;
  return s.name.startsWith('local__') ? tr('本机 · {0}', s.name.slice(7)) : s.name;
}

const stepUrl = (s: NonNullable<Msg['content']['steps']>[number]) => s.sourceUrl ?? (s.args as { url?: string } | undefined)?.url ?? '';
const isHttp = (u: string) => /^https?:\/\//i.test(u);

function stepThreadId(s: NonNullable<Msg['content']['steps']>[number]): string | null {
  if (s.name === 'spawn_thread') {
    for (const raw of [s.output, s.summary]) {
      if (!raw) continue;
      try {
        const j = JSON.parse(raw) as { threadId?: string };
        if (j.threadId) return j.threadId;
      } catch {
        const m = /"threadId"\s*:\s*"([0-9a-f-]{36})"/i.exec(raw);
        if (m) return m[1];
      }
    }
  }
  if (s.name === 'thread_result') {
    const id = (s.args as { threadId?: string } | undefined)?.threadId;
    if (id) return id;
  }
  return null;
}

function stepText(s: NonNullable<Msg['content']['steps']>[number]) {
  if (s.name === 'web_fetch') { const u = stepUrl(s); return u ? tr('读取网页：{0}', safeHost(u)) : tr('读取网页'); }
  if (s.name === 'media_link') { const u = stepUrl(s); return s.running ? tr('正在解析链接…') : u ? tr('解析链接：{0}', safeHost(u)) : tr('解析链接'); }
  if (s.name === 'video_inspect') { const a = (s.args ?? {}) as { start?: string | number; end?: string | number }; return tr('查看视频片段{0}', a.start != null ? `：${a.start}${a.end != null ? `–${a.end}` : ''}` : ''); }
  if (s.name === 'spawn_thread') { const a = (s.args ?? {}) as { title?: string }; return a.title ? tr('派出子线程：{0}', a.title) : tr('派出子线程'); }
  const a = (s.args ?? {}) as { query?: string; content?: string; command?: string; name?: string; path?: string };
  const detail = a.query ?? a.command ?? a.path ?? a.name ?? a.content ?? ''; // 写文件时显示路径，不是内容
  const memorySaved = s.name === 'memory_save' && !s.running && !s.error && /^(已更新记忆。|已保存。)/.test(s.output ?? ''); // i18n-ignore server tool results
  const name = memorySaved ? tr('已更新记忆') : s.name === 'web_search' && !s.running && !s.error ? tr('已联网搜索') : s.name === 'generate_image' ? (s.running ? tr('正在生成图片…') : s.error ? tr('生成图片') : tr('已生成图片')) : nameOf(s);
  return `${name}${detail ? `${tr('：')}${detail}` : ''}`;
}

function isMemorySavedStep(s: NonNullable<Msg['content']['steps']>[number]) {
  return s.name === 'memory_save' && !s.running && !s.error && /^(已更新记忆。|已保存。)/.test(s.output ?? ''); // i18n-ignore server tool results
}

function extractMemoryId(output?: string): string | null {
  const m = /\[memory_id=([0-9a-f-]+)\]/i.exec(output ?? '');
  return m ? m[1] : null;
}

function MemoryNoticeCard({ step }: { step: NonNullable<Msg['content']['steps']>[number] }) {
  const args = (step.args ?? {}) as { content?: string; previous?: string };
  const content = (args.content ?? '').trim();
  const previous = (args.previous ?? '').trim();
  const [state, setState] = useState<'saved' | 'undoing' | 'undone' | 'err'>('saved');
  const [errMsg, setErrMsg] = useState('');

  async function undo() {
    setState('undoing'); setErrMsg('');
    try {
      let id = extractMemoryId(step.output);
      if (!id && content) {
        const res = await api<{ data: { id: string; content: string }[] }>('/memories');
        id = (res.data ?? []).find(x => x.content.trim() === content)?.id ?? null;
      }
      if (!id) throw new Error(tr('未找到对应记忆，可能已被修改或删除'));
      if (previous) {
        await api(`/memories/${encodeURIComponent(id)}`, 'PATCH', { content: previous });
      } else {
        await api(`/memories/${encodeURIComponent(id)}`, 'DELETE');
      }
      setState('undone');
    } catch (e) {
      setState('err');
      setErrMsg(e instanceof Error ? e.message : tr('撤销失败'));
    }
  }

  return (
    <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] px-3.5 py-2.5 text-sm max-w-xl">
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[13px] font-medium text-[var(--lx-text)]">
          <BookmarkCheck size={14} className="text-[var(--lx-accent)] shrink-0" />
          {state === 'undone' ? tr('已撤销记忆改动') : previous ? tr('已更新记忆') : tr('已保存记忆')}
        </span>
        {state !== 'undone' && (
          <button
            type="button"
            disabled={state === 'undoing'}
            onClick={() => void undo()}
            className="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-xs text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)] disabled:opacity-50"
          >
            <RotateCcw size={12} />
            {state === 'undoing' ? tr('撤销中…') : tr('撤销')}
          </button>
        )}
      </div>
      {content && (
        <div className={cx('mt-1 text-[13px] text-[var(--lx-text-2)] break-words', state === 'undone' && 'line-through opacity-60')}>
          {content}
        </div>
      )}
      {previous && state !== 'undone' && (
        <div className="mt-1 text-[11.5px] text-[var(--lx-text-3)] break-words">
          {tr('原记忆：{0}', previous)}
        </div>
      )}
      {state === 'err' && errMsg && <div className="mt-1 text-xs text-[var(--lx-danger)]">{errMsg}</div>}
    </div>
  );
}

/** 步骤里的报错是给模型看的中文原文，常见的几种按界面语言显示 */
function stepError(e: string) {
  const known: Record<string, string> = {
    '用户拒绝了这次操作': tr('用户拒绝了这次操作'), '用户拒绝了这次调用': tr('用户拒绝了这次调用'), '用户拒绝了权限申报': tr('用户拒绝了权限申报'),
    '已停止，没有执行': tr('已停止，没有执行'), '已取消': tr('已取消'), '已停止': tr('已停止'),
    '请求超时，请稍后重试': tr('请求超时，请稍后重试'), '网络连接失败，请稍后重试': tr('网络连接失败，请稍后重试'),
  };
  return known[e.trim()] ?? e;
}

/** 步骤摘要：固定句式按界面语言显示；结构化数据是给模型看的，不原样显示 */
function stepSummary(s: string) {
  const n = /^找到 (\d+) 条结果$/.exec(s);
  if (n) return tr('找到 {0} 条结果', n[1]);
  if (s === '没有找到结果') return tr('没有找到结果');
  return /^\s*[[{]/.test(s) ? '' : s;
}

const safeHost = (u: string) => { try { return new URL(u).host; } catch { return u; } };

export function MessageBody({ m, onOpenArtifact, onOpenThread, activeArtifact, onApprove, onReuseImage, live = false }: {
  m: Msg; onOpenArtifact: (a: Artifact) => void; onOpenThread?: (threadId: string) => void; activeArtifact?: string; onApprove?: (callId: string, allow: boolean) => void;
  onReuseImage?: (g: Generation) => void;
  /** 这条消息正在接收流式输出：正文用“显示文本追赶已接收文本”的平滑渲染（见 lib/smoothStream.ts） */
  live?: boolean;
}) {
  const c = m.content;
  const cites = c.citations ?? [];
  const text = useSmoothText(c.text ?? '', live && m.status === 'streaming');
  const segs = splitArtifacts(text);
  const [thinkOpen, setThinkOpen] = useState(false);
  const reduced = useReducedMotion();
  const hasMedia = !!(c.media && c.media.length > 0);
  const visibleSteps = (c.steps ?? []).filter(s => !(hasMedia && s.name === 'generate_image' && !s.error && !s.confirming));
  const hasVisibleOutput = segs.some(sg => sg.kind === 'artifact' || sg.text.trim().length > 0);
  const reasoningText = (c.reasoning ?? '').trim();
  const hasRunningStep = visibleSteps.some(s => s.running);
  // 单一思考状态机：仅在尚无可见输出、无运行中工具步骤、无媒体生成时处于思考中；整条消息只渲染一个思考槽位，彻底避免双思考窗口
  const thinkingNow = m.status === 'streaming' && !hasVisibleOutput && !hasRunningStep && !hasMedia;
  const reasoningHidden = !!(c.reasoningInfo && (c.reasoningInfo.hidden || c.reasoningInfo.visibility === 'none' || c.reasoningInfo.visibility === 'encrypted'));
  const isEncryptedReasoning = c.reasoningInfo?.hidden === 'encrypted' || c.reasoningInfo?.visibility === 'encrypted';

  const thinkingBlock = reasoningText ? (
    <div className="text-sm text-[var(--lx-text-2)]">
      <button
        type="button"
        aria-expanded={thinkOpen}
        onClick={() => setThinkOpen(o => !o)}
        className="cursor-pointer select-none inline-flex items-center gap-2 py-1 -ml-1 px-1.5 rounded-md hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-colors duration-150 ease-[var(--lx-ease-out)]"
      >
        {thinkingNow ? <ThinkingMark size={16} /> : <ChevronRight size={14} className={cx('transition-transform duration-150 ease-[var(--lx-ease-out)]', thinkOpen && 'rotate-90')} />}
        <ThinkingLabel active={thinkingNow}>
          {thinkingNow ? tr('思考中…') : (c.reasoningInfo?.visibility === 'summary' ? tr('思考摘要') : tr('思考过程'))}{c.reasoningInfo?.auto && c.reasoningInfo.effort ? tr('（自动：{0}）', effortLabel[c.reasoningInfo.effort] ?? c.reasoningInfo.effort) : ''}
        </ThinkingLabel>
        {thinkingNow && <ChevronRight size={13} className={cx('text-[var(--lx-text-3)] transition-transform duration-150 ease-[var(--lx-ease-out)]', thinkOpen && 'rotate-90')} />}
      </button>
      <AnimatePresence initial={false}>
        {thinkOpen && (
          <motion.div
            initial={reduced ? { opacity: 0 } : { opacity: 0, height: 0 }}
            animate={reduced ? { opacity: 1 } : { opacity: 1, height: 'auto' }}
            exit={reduced ? { opacity: 0 } : { opacity: 0, height: 0 }}
            transition={{ duration: reduced ? 0.1 : 0.2, ease: EASE_OUT }}
            className="overflow-hidden"
          >
            <div className="mt-1.5 pl-4 border-l-2 border-[var(--lx-border)] whitespace-pre-wrap max-h-[42dvh] overflow-y-auto overscroll-contain">{c.reasoning}</div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  ) : thinkingNow ? (
    <ThinkingIndicator
      label={
        c.reasoningInfo?.used && (c.reasoningInfo.hidden || c.reasoningInfo.visibility === 'none') && !isEncryptedReasoning
          ? tr('思考中（该模型不展示思考过程）')
          : tr('思考中…')
      }
      size={18}
    />
  ) : m.status !== 'streaming' && c.reasoningInfo?.used && reasoningHidden ? (
    <div className="text-sm text-[var(--lx-text-2)] inline-flex items-center gap-2" role="status">
      <span aria-hidden className="inline-flex items-center">·</span>
      <span>
        {isEncryptedReasoning
          ? tr('已进行思考（内容已加密，无法查看）')
          : tr('已进行思考（该模型不展示思考过程）')}
      </span>
    </div>
  ) : null;

  return (
    <div className="flex flex-col gap-3">
      {thinkingBlock}
      {visibleSteps.length > 0 && (
        <ol className="flex flex-col gap-1.5" aria-label={tr('工具步骤')}>
          {visibleSteps.map(s => (
            <li key={s.id} className="flex flex-col gap-2">
              {isMemorySavedStep(s) ? (
                <MemoryNoticeCard step={s} />
              ) : (
              <div className="flex flex-wrap items-start gap-x-2 gap-y-0.5 min-w-0 text-sm text-[var(--lx-text-2)]">
                <span aria-hidden className="shrink-0 h-5 inline-flex items-center">
                  {s.error ? <AlertTriangle size={14} className="text-[var(--lx-warning)]" /> : s.running ? <ThinkingMark size={15} /> : s.name === 'web_search' || s.name === 'web_fetch' ? <Globe size={14} /> : <Check size={14} />}
                </span>
                <span className="min-w-0 max-w-full flex-[1_1_14rem] truncate" title={stepText(s)}>{stepText(s)}</span>
                {s.name === 'web_fetch' && isHttp(stepUrl(s)) && (
                  <a href={stepUrl(s)} target="_blank" rel="noopener noreferrer" title={s.title || stepUrl(s)} className="text-xs leading-5 text-[var(--lx-accent)] hover:underline min-w-0 max-w-full sm:max-w-[40%] truncate">{s.title || tr('来源')}</a>
                )}
                {!s.running && !s.link && (() => {
                  const tid = !s.error ? stepThreadId(s) : null;
                  if (tid && onOpenThread) {
                    return (
                      <button type="button" onClick={() => onOpenThread(tid)} className="text-xs leading-5 text-[var(--lx-accent)] hover:underline font-medium shrink-0">{tr('查看子线程 →')}</button>
                    );
                  }
                  const summary = s.error ? stepError(s.error) : (s.name === 'spawn_thread' ? tr('已派出') : stepSummary(s.summary ?? ''));
                  return <span className="text-xs leading-5 text-[var(--lx-text-3)] min-w-0 max-w-full break-words">{summary}</span>;
                })()}
              </div>
              )}
              {s.link && !s.error && <LinkCardView link={s.link} />}
              {s.confirming && (
                <div role="alertdialog" aria-label={tr('需要确认')} className="lx-pop p-4 flex flex-col gap-3 max-w-md" style={{ borderRadius: 'var(--lx-radius-card)' }}>
                  <div className="flex items-center gap-2 text-sm font-medium"><Wrench size={16} />{tr('允许调用「')}{nameOf(s)}{tr('」吗？')}</div>
                  <pre className="text-xs font-mono whitespace-pre-wrap break-all max-h-36 overflow-auto rounded-lg bg-[var(--lx-hover)] p-2.5 text-[var(--lx-text-2)]">{JSON.stringify(s.args ?? {}, null, 2)}</pre>
                  <div className="flex gap-2">
                    <Button variant="primary" size="sm" onClick={() => onApprove?.(s.id, true)}>{tr('允许一次')}</Button>
                    <Button size="sm" onClick={() => onApprove?.(s.id, false)}>{tr('拒绝')}</Button>
                  </div>
                </div>
              )}
            </li>
          ))}
        </ol>
      )}
      {hasMedia && <div className="flex flex-col gap-3">{c.media!.map(x => <GenerationInline key={x.generationId} id={x.generationId} onReuse={onReuseImage} />)}</div>}
      {m.role === 'assistant' && m.status === 'done' && !c.text?.trim() && !c.error && !visibleSteps.length && !hasMedia && !c.files?.length && (
        <div className="text-sm text-[var(--lx-text-2)]" role="status">{tr('模型没有返回内容，可以重新生成或换个模型。')}</div>
      )}
      {segs.map((sg, i) =>
        sg.kind === 'text' ? (
          sg.text.trim() ? <Markdown key={i} text={sg.text} cites={cites} streaming={m.status === 'streaming' && i === segs.length - 1} /> : null
        ) : (
          <button key={i} type="button" onClick={() => onOpenArtifact(sg.artifact)}
            className={`flex items-center gap-3 px-4 py-3 text-left w-full max-w-sm border bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985] ${activeArtifact === sg.artifact.identifier ? 'border-[var(--lx-accent)]' : 'border-[var(--lx-border)]'}`}
            style={{ borderRadius: 'var(--lx-radius-card)' }}>
            <span aria-hidden className="grid place-items-center h-10 w-10 rounded-lg bg-[var(--lx-hover)] text-[var(--lx-text-2)]">
              {sg.artifact.type === 'html' ? <Globe size={20} /> : sg.artifact.type === 'svg' ? <ImageIcon size={20} /> : <FileCode2 size={20} />}
            </span>
            <span className="min-w-0">
              <span className="block font-medium truncate">{sg.artifact.title}</span>
              <span className="block text-xs text-[var(--lx-text-2)]">{sg.artifact.partial ? tr('生成中…') : tr('{0} · 点击打开', sg.artifact.type)}</span>
            </span>
          </button>
        ),
      )}
      {m.role === 'assistant' && c.files && c.files.length > 0 && (
        <div className="flex flex-col gap-2" aria-label={tr('交付的文件')}>{c.files.map(f => <FileCard key={f.id} f={f} />)}</div>
      )}
      {cites.length > 0 && (
        <div className="flex flex-col gap-2">
          <div className="text-xs text-[var(--lx-text-3)]">{tr('来源 · ')}{cites.length}</div>
          <ol className="flex flex-wrap gap-2">
            {cites.map(x => {
              const safe = safeHttpUrl(x.url);
              return (
                <li key={x.n} className="min-w-0 max-w-full">
                  <a href={safe || '#'} onClick={e => { e.preventDefault(); if (safe) getHost().openExternal(safe); }} title={x.snippet ?? x.title}
                    className="flex items-center gap-2 min-w-0 max-w-[min(260px,100%)] px-3 py-1.5 text-sm border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]"
                    style={{ borderRadius: 'var(--lx-radius-pill)' }}>
                    <span className="text-xs text-[var(--lx-text-3)] shrink-0">{x.n}</span>
                    <span className="min-w-0 flex-1 truncate">{x.title || safeHost(x.url)}</span>
                    <span className="text-xs text-[var(--lx-text-3)] truncate max-w-[110px] shrink-[2] hidden sm:inline">{safeHost(x.url)}</span>
                  </a>
                </li>
              );
            })}
          </ol>
        </div>
      )}
    </div>
  );
}
