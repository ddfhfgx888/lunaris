// 消息树：从叶子回溯得到当前分支；同一父节点的多个子节点即“版本”。
export type Step = { id: string; name: string; args?: unknown; summary: string; output?: string; error?: string; running?: boolean; confirming?: boolean; label?: string; sourceUrl?: string; title?: string; link?: LinkCard };
/** media_link 的链接卡片（tool.result.link / steps[].link） */
export type LinkCard = { videoId?: string; status?: string; platform?: string; platformName?: string; url?: string; title?: string; author?: string; cover?: string; durationSec?: number; published?: string };
export type Citation = { n: number; title: string; url: string; snippet?: string };
/** 附件 / 交付文件。助手消息里的 files 来自 sandbox_export_file（file.created），带 size 与 kind（file | folder） */
export type FileRef = { id: string; name: string; mime: string; size?: number; kind?: string; previewUrl?: string; previewText?: string };

/** SSE model.routed：混合模式下本条回答实际由哪个模型完成；同时保存在助手消息 content.routed，刷新后仍在 */
export type Routed = { model: string; displayName: string; slot: string; reason: string };

export type ReasoningInfo = { visibility: 'full' | 'summary' | 'none' | 'encrypted'; used: boolean; hidden?: 'not_returned' | 'encrypted'; effort?: string; auto?: boolean };
export type Msg = {
  id: string; parentId: string | null; role: 'user' | 'assistant';
  content: { text: string; media?: { generationId: string; kind: 'image' | 'video' }[]; reasoning?: string; reasoningInfo?: ReasoningInfo; error?: string; steps?: Step[]; citations?: Citation[]; files?: FileRef[]; truncated?: boolean; routed?: Routed };
  status: string; model?: string | null;
  /** 团队对话里的发言人 */
  authorId?: string; author?: string;
};

/** 数据异常（父子关系成环、父消息缺失）时返回能走到的部分，不会无限循环。 */
export function pathTo(msgs: Msg[], leafId: string | null): Msg[] {
  const byId = new Map(msgs.map(m => [m.id, m]));
  const startId = leafId ?? (msgs.length > 0 ? msgs[msgs.length - 1].id : null);
  const out: Msg[] = [];
  const seen = new Set<string>();
  for (let cur = startId ? byId.get(startId) : undefined; cur && !seen.has(cur.id); cur = cur.parentId ? byId.get(cur.parentId) : undefined) { seen.add(cur.id); out.push(cur); }
  return out.reverse();
}

export function siblings(msgs: Msg[], m: Msg): Msg[] {
  return msgs.filter(x => x.parentId === m.parentId && x.role === m.role);
}

// 切换到某个版本后，沿着最新的子节点走到叶子
export function deepestLeaf(msgs: Msg[], from: Msg): string {
  let cur = from;
  const seen = new Set<string>();
  for (;;) {
    seen.add(cur.id);
    const kids = msgs.filter(x => x.parentId === cur.id && !seen.has(x.id));
    if (!kids.length) return cur.id;
    cur = kids[kids.length - 1];
  }
}
