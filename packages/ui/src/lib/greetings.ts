import { tr } from '../i18n';
// 对话首页空状态问候语语料库（参考 Claude.ai 首页动态问候体系）：
//   - 6 个自然时段（深夜 / 清晨 / 上午 / 午间 / 下午 / 夜晚）
//   - 星期与周末感知（周一 / 周三 / 周五 / 周末）
//   - 通用对话开场语料 + 编程模式专属语料
//   - 智能称呼处理（仅在昵称自然且非纯数字时带入称呼，避免生硬拼接）
//   - 去重记忆：同一会话连续新建对话不会连着抽到同一句

export type GreetingContext = {
  mode?: 'chat' | 'code';
  temporary?: boolean;
  /** 个性化里专门指定的首页问候称呼（最高优先级） */
  greetingName?: string | null;
  /** 个性化里的日常称呼（次优先级） */
  nickname?: string | null;
  /** 是否在首页问候语中展示称呼；false 时始终使用不含称呼的纯问候语 */
  showGreetingName?: boolean;
  displayName?: string | null;
  email?: string | null;
  now?: Date;
  avoid?: string;
};

type Slot = 'lateNight' | 'earlyMorning' | 'morning' | 'noon' | 'afternoon' | 'evening';

const WEEKDAYS = [tr('周日'), tr('周一'), tr('周二'), tr('周三'), tr('周四'), tr('周五'), tr('周六')] as const;

/** 仅当昵称看起来是自然人名/网名时返回称呼，避免拼接纯数字 QQ 号或长随机串 */
export function friendlyName(displayName?: string | null, email?: string | null): string {
  const dn = (displayName ?? '').trim();
  if (dn && dn.length <= 16 && !/^\d+$/.test(dn)) return dn;
  const local = (email ?? '').split('@')[0]?.trim() ?? '';
  if (local && local.length >= 2 && local.length <= 12 && /^[a-zA-Z\u4e00-\u9fa5][a-zA-Z0-9_\u4e00-\u9fa5-]*$/.test(local) && !/^\d+$/.test(local)) {
    return local;
  }
  return '';
}

function timeSlot(hour: number): Slot {
  if (hour < 5) return 'lateNight';
  if (hour < 9) return 'earlyMorning';
  if (hour < 12) return 'morning';
  if (hour < 14) return 'noon';
  if (hour < 18) return 'afternoon';
  return 'evening';
}

// 模板中 `{name}` 表示有自然称呼时使用，无称呼时自动回退到不含 `{name}` 的句式或去掉称呼
const SLOT_CORPUS: Record<Slot, string[]> = {
  lateNight: [
    tr('夜深了'),
    tr('夜深了，{name}'),
    tr('夜猫子上线了，{name}'),
    tr('这么晚了，还在忙什么？'),
    tr('深夜的灵感，值得记下来'),
    tr('还没睡呀，{name}'),
    tr('万籁俱寂，正好静心思考'),
    tr('熬夜赶工中？我陪你'),
    tr('夜色正浓，有什么想聊的？'),
    tr('深夜开工，先从哪里切入？'),
    tr('凌晨的思路往往最清澈'),
    tr('夜深人静，慢慢想就好'),
    tr('灯还亮着，今晚想推进什么？'),
    tr('深夜模式，随时待命'),
  ],
  earlyMorning: [
    tr('早安，{name}'),
    tr('起得真早，{name}'),
    tr('清晨好，今天从哪件事开始？'),
    tr('早起的人，今天有什么计划？'),
    tr('新的一天，一切就绪'),
    tr('晨光正好，想先处理什么？'),
    tr('早安，先理一理今天的思路？'),
    tr('刚泡好咖啡？我们随时开始'),
    tr('早上好，今天想推进点什么？'),
    tr('清晨的头脑最清爽'),
    tr('新一天开始了，从哪里入手？'),
  ],
  morning: [
    tr('早上好，{name}'),
    tr('上午好，今天有什么安排？'),
    tr('又见面了，{name}'),
    tr('精力正充沛，先攻克哪一项？'),
    tr('{weekday}上午，想做点什么？'),
    tr('一切就绪，随时可以开始'),
    tr('上午好，有什么想法想聊聊？'),
    tr('开新坑，还是接着上次继续？'),
    tr('早上好，今天要解决什么问题？'),
    tr('把今天最重要的事拆一拆吧'),
    tr('上午状态不错，从哪儿切入？'),
  ],
  noon: [
    tr('中午好，{name}'),
    tr('午休间隙，想到什么新点子了吗？'),
    tr('半天过去了，进展还顺利吗？'),
    tr('午间小憩后，下午打算做什么？'),
    tr('中午好，需要我帮着整理一下吗？'),
    tr('趁着午后，把灵感落下来吧'),
    tr('午间好，有什么我可以搭把手的？'),
  ],
  afternoon: [
    tr('下午好，{name}'),
    tr('下午好，今天进展如何？'),
    tr('午后时光，想一起打磨什么？'),
    tr('回来继续了，{name}'),
    tr('有什么卡壳的地方，我们一起看'),
    tr('下午的专注时刻，从哪里开始？'),
    tr('{weekday}下午，有什么新念头？'),
    tr('手头的事情，需要搭把手吗？'),
    tr('下午好，继续推进还是换个思路？'),
    tr('随时待命，想聊点什么？'),
    tr('喝口水，我们接着往下走'),
  ],
  evening: [
    tr('晚上好，{name}'),
    tr('今晚想聊点什么？'),
    tr('忙碌了一天，晚上好，{name}'),
    tr('晚间时刻，有灵感来了吗？'),
    tr('夜幕降临，适合静心写点东西'),
    tr('晚上好，是收尾还是开个新思路？'),
    tr('今晚有什么想探索的？'),
    tr('{weekday}的夜晚，慢慢聊'),
    tr('晚上好，随时可以开始'),
    tr('一天快结束了，还有什么想梳理的？'),
    tr('晚风正好，今天想聊什么？'),
  ],
};

// 星期与周末特色语料（类 Claude 的 Happy Monday / Happy Friday / Weekend 问候）
const DAY_CORPUS: Partial<Record<number, string[]>> = {
  0: [
    tr('周日愉快，{name}'),
    tr('周日时光，适合慢下来想想新点子'),
    tr('周末还没结束，想聊点轻松的吗？'),
    tr('周日好，为下周做点准备还是随心探索？'),
  ],
  1: [
    tr('周一好，{name}'),
    tr('新的一周开始了，先定个重点？'),
    tr('周一开工，需要帮忙梳理待办吗？'),
    tr('稳住节奏，周一我们一步步来'),
    tr('新一周的起点，今天先搞定什么？'),
  ],
  3: [
    tr('周三了，这周已经过半'),
    tr('周中好，{name}，进展还顺利吗？'),
    tr('周三正好复盘一下，接下来先做什么？'),
  ],
  5: [
    tr('周五快乐，{name}'),
    tr('终于到周五了，今天先收哪份尾？'),
    tr('周五好，把这周最后几件事漂亮收官'),
    tr('周末在望，有什么收尾工作交给我？'),
  ],
  6: [
    tr('周末愉快，{name}'),
    tr('周末好，是放松一下，还是折腾点有趣的项目？'),
    tr('难得的周末，想聊点轻松的还是深度思考？'),
    tr('自由的周末，有什么突发奇想吗？'),
  ],
};

// 通用常青开场语料（参考 Claude.ai 经典 "Back at it" / "What's on your mind?" / "Good to see you"）
const UNIVERSAL_CORPUS: string[] = [
  tr('今天想一起做点什么？'),
  tr('脑海里有什么想法？'),
  tr('很高兴再见到你，{name}'),
  tr('我们从哪里开始？'),
  tr('有什么我可以帮你的？'),
  tr('准备好了，{name}'),
  tr('想探索点什么新鲜事？'),
  tr('说说你的想法，我们一起推演'),
  tr('遇到什么有趣的问题了吗？'),
  tr('起草、分析，还是随便聊聊？'),
  tr('有新灵感了，还是继续上次的？'),
  tr('想好下一步了吗？随时告诉我'),
  tr('把复杂的问题交给我一起拆解'),
  tr('我在，今天聊点什么？'),
];

// 编程模式（Code）专属语料
const CODE_CORPUS: string[] = [
  tr('今天想构建什么？'),
  tr('准备写点什么，{name}？'),
  tr('开个新项目，还是修个棘手的 Bug？'),
  tr('工作区已就绪，从哪个文件开始？'),
  tr('说说需求，我们一起把它落地'),
  tr('重构、调试，还是从零搭原型？'),
  tr('代码上下文已就位，随时开工'),
  tr('把想法变成可运行的代码'),
  tr('遇到报错了吗？贴过来一起看'),
  tr('想先写计划，还是直接动手改？'),
];

function renderTemplate(tpl: string, name: string, weekday: string): string | null {
  if (tpl.includes('{name}') && !name) return null;
  return tpl.replace(/\{name\}/g, name).replace(/\{weekday\}/g, weekday);
}

/** 按优先级解析首页问候称呼：关闭展示 → 空；首页称呼 → 日常称呼 → 账号昵称/邮箱前缀 */
export function resolveGreetingName(ctx: GreetingContext = {}): string {
  if (ctx.showGreetingName === false) return '';
  const explicitGreeting = (ctx.greetingName ?? '').trim();
  if (explicitGreeting) return explicitGreeting;
  const explicitNick = (ctx.nickname ?? '').trim();
  if (explicitNick) return explicitNick;
  return friendlyName(ctx.displayName, ctx.email);
}

/** 用于设置页实时预览当前首页问候效果 */
export function previewGreeting(ctx: GreetingContext = {}): string {
  const name = resolveGreetingName(ctx);
  return name ? tr('很高兴再见到你，{0}', name) : tr('今天想推进什么？');
}

/** 结合当前时间、星期、模式与用户称呼，挑一句自然且不与上一次重复的问候语 */
export function pickGreeting(ctx: GreetingContext = {}): string {
  if (ctx.temporary) return tr('临时对话');
  const now = ctx.now ?? new Date();
  const hour = now.getHours();
  const day = now.getDay();
  const weekday = WEEKDAYS[day] ?? '';
  const name = resolveGreetingName(ctx);

  const rawPool: string[] = [];
  if (ctx.mode === 'code') {
    rawPool.push(...CODE_CORPUS);
    // 深夜或清晨编程加一点温柔陪伴感
    if (hour < 5) rawPool.push(tr('深夜还在写代码？我陪你'), tr('夜深了，先解完这个 Bug 就休息吧'));
    else if (hour < 9) rawPool.push(tr('早起写代码，思路最清晰'));
  } else {
    const slot = timeSlot(hour);
    // 时段语料权重更高（加 2 份），确保大部分时候贴合当下时刻，同时自然穿插星期与通用语料
    rawPool.push(...SLOT_CORPUS[slot], ...SLOT_CORPUS[slot]);
    const dayLines = DAY_CORPUS[day];
    if (dayLines) rawPool.push(...dayLines);
    rawPool.push(...UNIVERSAL_CORPUS);
  }

  const candidates: string[] = [];
  for (const tpl of rawPool) {
    const rendered = renderTemplate(tpl, name, weekday);
    if (rendered) candidates.push(rendered);
  }
  if (candidates.length === 0) return tr('有什么我可以帮你的？');

  const filtered = ctx.avoid && candidates.length > 1 ? candidates.filter(x => x !== ctx.avoid) : candidates;
  const list = filtered.length > 0 ? filtered : candidates;
  const idx = Math.floor(Math.random() * list.length);
  return list[idx];
}
