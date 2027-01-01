// 官网页面。每段文字写成 t('中文', 'English')。
// 产品名一律写 Lunaris：服务端返回页面时会换成后台设置的品牌名。
// 套餐、价格、下载版本、联系方式都不写在这里，由 site.js 从公开接口读取。

export const LANGS = ['zh', 'en'];

const arrow = '<svg class="i" viewBox="0 0 16 16" aria-hidden="true"><path d="M3 8h10M9 4l4 4-4 4"/></svg>';

const SHOT_ALT = {
  search: ['对话界面：回答里标着来源编号，下方列出两个来源', 'Chat view: an answer with numbered citations and its two sources below'],
  make: ['左边是对话，右边是刚做好的咖啡试喝对比页', 'A chat on the left and the finished coffee tasting page on the right'],
  project: ['项目里的对话，旁边是这个项目的文件', 'A chat inside a project, next to the files of that project'],
  code: ['对话里给出的修复代码和测试用例', 'A fix and a test case written in the chat'],
  'team-home': ['团队首页：公告、最近的共享内容、我的额度和团队入口', 'Team home: the announcement, recent shared content, my limits and team links'],
  'team-usage': ['团队设置里的额度页：额度怎么分、团队额度和每位成员的用量', 'The limits page in team settings: how limits are shared, team credit and usage per member'],
};

/** 产品截图：深浅色各一张，窄屏换成手机界面。左上角的产品名是叠上去的文字，跟随后台品牌名。 */
function shot(c, scene, { cls = '', eager = false, brand = true } = {}) {
  const [zh, en] = SHOT_ALT[scene];
  const pic = th => `<picture class="only-${th}"><source media="(max-width: 640px)" srcset="${c.asset(`img/${scene}-${c.lang}-${th}-m.webp`)}" width="780" height="1520"><img src="${c.asset(`img/${scene}-${c.lang}-${th}.webp`)}" width="2040" height="1275" alt="${c.t(zh, en)}" loading="lazy" decoding="async"${eager ? ' fetchpriority="high"' : ''}></picture>`;
  return `<div class="shot ${cls}">${pic('light')}${pic('dark')}${brand ? '<span class="shot-brand" aria-hidden="true">Lunaris</span>' : ''}</div>`;
}

function phone(c, scene) {
  const [zh, en] = SHOT_ALT[scene];
  return `<div class="phone">${['light', 'dark'].map(th => `<img class="only-${th}" src="${c.asset(`img/${scene}-${c.lang}-${th}-m.webp`)}" width="780" height="1520" alt="${c.t(zh, en)}" loading="lazy" decoding="async">`).join('')}</div>`;
}

const openApp = (c, cls = 'btn') => `<a class="${cls}" href="/app/">${c.t('打开应用', 'Open the app')}</a>`;

const closing = c => `
<section class="closing">
  <div class="moon" aria-hidden="true"></div>
  <div class="wrap">
    <h2>${c.t('准备好开始了吗？', 'Start the next thing here.')}</h2>
    <div class="row">${openApp(c)}<a class="btn quiet" href="${c.to('download/')}">${c.t('下载客户端', 'Download')}</a></div>
  </div>
</section>`;

// ---------- 首页 ----------

const SHOWCASE = [
  ['search', '查资料', 'Research', '先搜索，再回答，并标出来源。', 'It searches first, then answers with its sources marked.'],
  ['make', '做成品', 'Create', '网页、图表、文档直接做出来，在对话旁边边看边改。', 'Pages, charts and documents appear next to the chat, ready to edit.'],
  ['project', '管项目', 'Projects', '把文件、说明和对话放进同一个项目，下次接着做。', 'Files, instructions and chats stay in one project, so you can pick it up later.'],
  ['code', '写代码', 'Code', '找出问题，改好，再补一条测试。', 'Find the bug, fix it, and add a test for it.'],
];

const home = c => `
<section class="hero">
  <div class="wrap">
    <h1>${c.t('从一个问题，<br>写到最后一稿。', 'From a question<br>to the final draft.')}</h1>
    <div class="hero-side">
      <p class="lead">${c.t('在同一段对话里查证资料、起草文档、制作网页。把文件和讨论放进项目，换台设备也能接着做。', 'Research, draft and build in one conversation. Keep files and discussions together in a project, ready on any device.')}</p>
      <div class="row">${openApp(c)}<a class="btn quiet" href="${c.to('plans/')}">${c.t('看套餐', 'See plans')}</a></div>
      <p class="note" data-registration></p>
    </div>
    <div class="moon" aria-hidden="true"></div>
    ${shot(c, 'make', { cls: 'hero-shot', eager: true })}
  </div>
</section>

<section class="wrap show" aria-labelledby="show-h">
  <h2 id="show-h">${c.t('看看你能做什么', 'Four everyday uses')}</h2>
  <div class="show-grid" data-tabs>
    <div class="show-tabs" role="tablist" aria-labelledby="show-h">
      ${SHOWCASE.map(([id, zh, en, dz, de], i) => `<button type="button" role="tab" id="tab-${id}" aria-controls="panel-${id}" aria-selected="${i === 0}"${i ? ' tabindex="-1"' : ''}><b>${c.t(zh, en)}</b><span>${c.t(dz, de)}</span></button>`).join('')}
    </div>
    <div class="show-panels">
      ${SHOWCASE.map(([id, , , dz, de], i) => `<div role="tabpanel" id="panel-${id}" aria-labelledby="tab-${id}" tabindex="0"${i ? ' hidden' : ''}><p class="show-cap">${c.t(dz, de)}</p>${shot(c, id)}</div>`).join('')}
    </div>
  </div>
</section>

<section class="wrap devices">
  <div class="devices-text">
    <h2>${c.t('随时接着上次的工作', 'Start on the computer, finish on the phone.')}</h2>
    <p class="lead">${c.t('对话、项目和文件跟着账号走。', 'Chats, projects and files follow your account.')}</p>
    <ul class="lines">
      <li><b>${c.t('网页版', 'Web')}</b><span>${c.t('打开浏览器就能用', 'Opens in any modern browser')}</span></li>
      <li><b>Windows</b><span>${c.t('桌面客户端 · 本地 Agent', 'Desktop app &amp; local agent')}</span></li>
      <li><b>macOS</b><span>${c.t('桌面客户端 · Apple Silicon / Intel', 'Desktop app · Apple Silicon &amp; Intel')}</span></li>
      <li><b>Android</b><span>${c.t('手机客户端', 'Phone app')}</span></li>
      <li><b>CLI</b><span>${c.t('终端编程代理 · 设备授权与权限控制', 'Terminal coding agent · Device auth &amp; permissions')}</span></li>
    </ul>
    <a class="more" href="${c.to('download/')}">${c.t('查看下载', 'See downloads')}${arrow}</a>
  </div>
  <div class="devices-art">${shot(c, 'project', { cls: 'wide' })}${phone(c, 'project')}</div>
</section>

<section class="wrap teaser" aria-labelledby="teaser-h">
  <div class="head"><h2 id="teaser-h">${c.t('套餐', 'Plans')}</h2><a class="more" href="${c.to('plans/')}">${c.t('完整对比', 'Compare plans')}${arrow}</a></div>
  <div data-plan-list aria-live="polite" aria-busy="true"></div>
  <noscript><p>${c.t('套餐和价格需要启用 JavaScript 才能显示。', 'Turn on JavaScript to see plans and prices.')}</p></noscript>
</section>

<section class="wrap service-links">
  <div><h2>${c.t('需要帮助？','Need a hand?')}</h2><p class="lead">${c.t('查找使用指南，或与客服讨论账号与账单问题。','Find guides or talk to support about your account and billing.')}</p></div>
  <div class="row"><a class="btn" href="${c.to('help/')}">${c.t('帮助中心','Help center')}</a><a class="more" href="/app/?support=1">${c.t('联系客服','Contact support')}${arrow}</a></div>
</section>
<section class="wrap own">
  <h2>${c.t('管理你的数据', 'Your content is yours to manage.')}</h2>
  <dl>
    <div><dt>${c.t('带得走', 'Take it with you')}</dt><dd>${c.t('在设置里一键导出资料、对话、记忆、项目和助手。', 'Export your profile, chats, memory, projects and assistants from settings.')}</dd></div>
    <div><dt>${c.t('不留痕', 'Leave no trace')}</dt><dd>${c.t('临时对话不存历史，也不读写记忆。', 'Temporary chats keep no history and never touch memory.')}</dd></div>
    <div><dt>${c.t('看得见', 'See what it remembers')}</dt><dd>${c.t('记住了什么，逐条可查、可改、可删；也可以整个关掉。', 'Read, edit or delete each memory, or turn memory off.')}</dd></div>
    <div><dt>${c.t('搬得来', 'Bring it over')}</dt><dd>${c.t('支持导入 ChatGPT 和 Claude 官方导出的对话。', 'Import chats from the official ChatGPT and Claude exports.')}</dd></div>
  </dl>
</section>
${closing(c)}`;

// ---------- 功能 ----------

const FEATURES = [
  ['ask', '提问与查证', 'Ask and verify', 'search', [
    ['换模型', 'Switch models', '同一个对话里可以换模型，可选范围由站点和套餐决定。', 'Change models within a chat. The choice depends on the site and your plan.'],
    ['联网搜索', 'Web search', '回答标出来源编号，点开就能看原文。', 'Answers carry numbered citations that open the source.'],
    ['深度研究', 'Deep research', '围绕一个问题多轮检索，整理成一份报告。', 'Searches a question over several rounds and writes a report.'],
    ['Live 实时对话与 Live2D', 'Live voice &amp; Live2D', '全模型支持多轮持续语音对话、实时字幕与语音球，内置 Live2D 虚拟人偶由模型实时操控表情与动作。', 'Continuous multi-turn voice chat with live captions, Voice Orb, and an interactive Live2D avatar driven by the model.'],
    ['听写与朗读', 'Dictation and read-aloud', '说出来变成文字，也可以让它读给你听，支持云端与浏览器自然语音无缝切换。', 'Speak instead of typing, or have answers read aloud with seamless cloud and browser voice playback.'],
  ]],
  ['make', '做出成品', 'Make something', 'make', [
    ['产物', 'Artifacts', '网页、图表、文档在对话旁边实时预览，可看代码、可下载。', 'Preview pages, charts and documents beside the chat. View the code or download it.'],
    ['图片', 'Images', '用文字生成图片，历史图片集中在图库里。', 'Generate images from text and find them again in the gallery.'],
    ['分享', 'Sharing', '把对话或产物发成一个链接，对方打开就能看。', 'Turn a chat or artifact into a link that others can open.'],
  ]],
  ['keep', '长期推进', 'Keep it going', 'project', [
    ['项目', 'Projects', '为一件事准备单独的文件、说明和对话。', 'Give one piece of work its own files, instructions and chats.'],
    ['记忆', 'Memory', '记住你的习惯和背景，内容由你检查和修改。', 'Remembers your preferences and context. You can check and change it.'],
    ['定时任务', 'Scheduled tasks', '到点自动运行，例如每周一早上整理一份摘要。', 'Runs on a schedule, such as a summary every Monday morning.'],
    ['助手', 'Assistants', '把常用的角色和要求存成助手，随时调用。', 'Save a role and its instructions as an assistant and use it again.'],
  ]],
  ['code', '代码与工具', 'Code and tools', 'code', [
    ['Code 会话', 'Code sessions', '在云端沙箱里写代码、运行、再修改。', 'Write, run and revise code in a cloud sandbox.'],
    ['连接器', 'Connectors', '通过 MCP 接上你常用的工具和数据。', 'Connect your tools and data through MCP.'],
    ['技能', 'Skills', '把做事的步骤打包成技能，需要时自动用上。', 'Package a way of working as a skill, used when it is needed.'],
    ['连接自己的电脑', 'Your own computer', '安装 Windows 客户端后，可以让它读取或操作自己的电脑。', 'With the Windows app, let it read from or work on your own computer.'],
    ['接口', 'API', '兼容 OpenAI 格式，用密钥接到你自己的程序里。', 'An OpenAI-compatible API for your own programs, with keys you create.'],
  ]],
];

const features = c => `
<section class="wrap page-head">
  <h1>${c.t('从一个问题，<br>到一件做完的事。', 'From a question<br>to something finished.')}</h1>
  <p class="lead">${c.t('有些功能需要本站管理员开启，或者由套餐决定。具体差别见', 'Some features depend on what the site administrator turns on, or on your plan. See the ')}<a class="link" href="${c.to('plans/')}#compare">${c.t('套餐对比', 'plan comparison')}</a>${c.t('。', '.')}</p>
  <nav class="jump" aria-label="${c.t('本页内容', 'On this page')}">${FEATURES.map(([id, zh, en]) => `<a href="#${id}">${c.t(zh, en)}</a>`).join('')}</nav>
</section>
${FEATURES.map(([id, zh, en, scene, items]) => `
<section class="wrap feat" id="${id}" aria-labelledby="${id}-h">
  <h2 id="${id}-h">${c.t(zh, en)}</h2>
  <dl>${items.map(([a, b, dz, de]) => `<div><dt>${c.t(a, b)}</dt><dd>${c.t(dz, de)}</dd></div>`).join('')}</dl>
  ${shot(c, scene)}
</section>`).join('')}
${closing(c)}`;

// ---------- 套餐 ----------

const FAQ = [
  ['怎么开通付费套餐？', 'How do I start a paid plan?', '登录后打开“设置 → 套餐与账单”。有兑换码就在那里输入；本站开通了在线支付时，也可以在同一页购买。', 'Sign in and open Settings → Plan &amp; billing. Enter a code there, or buy online if this site offers it.'],
  ['用量上限怎么计算？', 'How do usage limits work?', '按最近 5 小时和最近 7 天两个窗口计算，用过的部分会随时间恢复。设置里能看到两个窗口各用了多少。', 'Usage counts over the last 5 hours and the last 7 days, and frees up as time passes. Settings show both.'],
  ['用满之后还能继续吗？', 'What if I reach a limit?', '等窗口恢复，或者打开“额外用量”，用额外用量积分继续。没有打开时不会扣。', 'Wait for the window to free up, or turn on extra usage and continue with extra usage credits. They are never used unless you turn it on.'],
  ['套餐到期后会怎样？', 'What happens when a plan ends?', '自动回到本站的默认套餐。对话、项目和文件都还在。', 'You return to the default plan of this site. Your chats, projects and files stay.'],
  ['一个账号能在几种设备上用？', 'Which devices can I use?', '网页版、Windows、macOS、Android 与终端 CLI 都用同一个账号登录，共用同一份配额与安全风控策略。', 'The web, Windows, macOS, Android apps and terminal CLI share one account, quota, and security policy.'],
  ['价格由谁决定？', 'Who sets the prices?', '由本站的运营方设置，可能会调整。以开通时应用内显示的为准。', 'The operator of this site sets them and may change them. The price shown in the app when you sign up applies.'],
];

/** 答案里的 [buy]…[/buy] 只在能在线购买时显示，[code]…[/code] 相反 */
const cond = s => s.replace(/\[(buy|code)\]([\s\S]*?)\[\/\1\]/g, (_, k, x) => `<span data-buy="${k === 'buy' ? 'yes' : 'no'}"${k === 'buy' ? ' hidden' : ''}>${x}</span>`);
const faq = (c, list, attr) => `<section class="wrap faq" ${attr}>
  <h2>${c.t('常见问题', 'Questions')}</h2>
  <div>${list.map(([qz, qe, az, ae, paid]) => `<details${paid ? ' data-paid' : ''}><summary>${c.t(qz, qe)}</summary><p>${cond(c.t(az, ae))}</p></details>`).join('')}</div>
</section>`;

const plans = c => `
<section class="wrap page-head center">
  <h1>${c.t('选一档合适的。', 'Pick what fits.')}</h1>
  <p class="lead">${c.t('先看每一档有什么，再决定。', 'See what each one includes, then decide.')}</p>
  <div class="switches" data-plan-switches></div>
</section>
<section class="wrap plans" aria-label="${c.t('套餐', 'Plans')}">
  <div data-plans aria-live="polite" aria-busy="true"></div>
  <noscript><p class="state">${c.t('套餐和价格需要启用 JavaScript 才能显示。登录应用后也能在“设置 → 套餐与账单”里看到。', 'Turn on JavaScript to see plans and prices. They are also in the app under Settings → Plan &amp; billing.')}</p></noscript>
</section>
<section class="wrap compare" id="compare" data-compare hidden>
  <h2>${c.t('逐项对比', 'Compare in detail')}</h2>
  <div data-compare-body></div>
</section>
<section class="wrap steps" data-steps hidden>
  <h2>${c.t('用兑换码开通', 'Activate with a code')}</h2>
  <ol>
    <li><b>${c.t('拿到兑换码', 'Get a code')}</b><span>${c.t('兑换码由本站的运营方发放。', 'Codes come from the operator of this site.')}</span></li>
    <li><b>${c.t('登录并打开账单页', 'Open billing')}</b><span>${c.t('设置 → 套餐与账单 → 兑换码。', 'Settings → Plan &amp; billing → Redemption code.')}</span></li>
    <li><b>${c.t('输入后立即生效', 'Enter it')}</b><span>${c.t('页面会显示套餐和到期时间。', 'Your plan and its end date appear right away.')}</span></li>
  </ol>
  <a class="btn" href="/app/#settings/billing:redeem">${c.t('去兑换', 'Redeem a code')}</a>
</section>
<section class="wrap compare" data-team-tab hidden>
  <h2>${c.t('个人和团队，差在哪里', 'Individual or team')}</h2>
  ${teamVs(c)}
</section>
${faq(c, FAQ, 'data-faq')}
${faq(c, TEAM_FAQ, 'data-team-tab hidden')}`;

// ---------- 下载 ----------

const download = c => `
<section class="wrap page-head">
  <h1>${c.t('装上，或者直接打开。', 'Install it, or just open it.')}</h1>
  <p class="lead">${c.t('各端用同一个账号登录，内容会同步。', 'Sign in with one account and everything stays in sync.')}</p>
</section>
<section class="wrap dl">
  <div class="dl-row"><div><h2>${c.t('网页版', 'Web')}</h2><p>${c.t('不用安装，电脑和手机的浏览器都能打开。', 'Nothing to install. Works in desktop and phone browsers.')}</p></div>${openApp(c)}</div>
  <div class="dl-row"><div><h2>${c.t('Lunaris Code CLI（全屏 TUI）', 'Lunaris Code CLI (Full TUI)')}</h2><p>${c.t('原生零依赖终端 AI 编程工作台（OpenCode 引擎 · 免 sudo · 自动设备码登录 · 侧栏配额/Git/Diff/MCP）：', 'Native zero-dependency terminal AI coding workspace (OpenCode engine · zero sudo · auto device login · sidebar quota/Git/Diff/MCP): ')}<code data-cli-cmd>curl -fsSL https://www.lunariscloud.com/install.sh | sh &amp;&amp; "$HOME/.local/bin/lunaris"</code></p><p>${c.t('Windows PowerShell：', 'Windows PowerShell: ')}<code data-cli-win>irm https://www.lunariscloud.com/install.ps1 | iex</code></p></div><div class="row"><a class="btn quiet" href="/install.sh">${c.t('安装脚本', 'Installer')}</a><a class="btn quiet" href="${c.to('help/')}">${c.t('使用说明', 'Docs')}</a></div></div>
  <div data-downloads aria-live="polite" aria-busy="true"></div>
  <noscript><p class="state">${c.t('客户端下载需要启用 JavaScript 才能显示。', 'Turn on JavaScript to see app downloads.')}</p></noscript>
</section>
<section class="wrap dl-help" data-dl-help hidden>
  <h2>${c.t('安装时可能遇到', 'While installing')}</h2>
  <dl>
    <div><dt>${c.t('Windows 提示“已保护你的电脑”', 'Windows shows a SmartScreen notice')}</dt><dd>${c.t('先核对上方的 SHA-256 与文件一致，再点“更多信息 → 仍要运行”。', 'Check that the SHA-256 above matches your file, then choose More info → Run anyway.')}</dd></div>
    <div><dt>${c.t('Android 询问是否允许安装', 'Android asks for permission')}</dt><dd>${c.t('为当前浏览器打开“允许安装未知应用”，装好后可以再关掉。', 'Allow this browser to install unknown apps. You can turn that off again afterwards.')}</dd></div>
  </dl>
</section>`;

// ---------- 团队 ----------

// 每组：[id, 标题, 条目]。条目最后一项为 true 表示只在开启计费的站点有意义。
const TEAM_FEATURES = [
  ['start', '一起开始', 'Start together', [
    ['单独的团队空间', 'A space for the team', '创建团队时会一步步带着做完：邀请成员、写团队指令、建知识库。个人空间不受影响。', 'Setup walks you through invitations, team instructions and knowledge. Personal spaces stay as they are.'],
    ['团队首页和公告', 'Home and announcements', '打开就能看到最近共享的内容和团队公告。网页版、Windows 和 Android 都能用。', 'See recent shared work and the team announcement as soon as you open it, on the web, Windows or Android.'],
    ['用链接或邮箱邀请', 'Invite by link or email', '对方看清是哪个团队、什么角色，确认后才会加入。', 'People see the team and their role first, and join only after they accept.'],
    ['角色和移交', 'Roles and handover', '可以自定义角色和权限，也可以把团队移交给另一位成员。', 'Create custom roles with their own permissions, or hand the team over to another member.'],
  ]],
  ['work', '一起做事', 'Work together', [
    ['共享对话', 'Shared chats', '对话默认只有自己能看到，设为团队可见后同事才能打开。团队项目里的新对话默认全队可见。', 'A chat is private until you share it. New chats inside a team project start out visible to the team.'],
    ['团队项目', 'Team projects', '同一件事的文件、说明和对话放在一起，成员都能接着做。', 'Files, instructions and chats for one piece of work, open to the team.'],
    ['团队助手', 'Team assistants', '把好用的助手分享给全队，还能看到用过几次、几个人用过。', 'Share assistants with everyone and see how often each one is used.'],
    ['团队知识库', 'Team knowledge', '上传手册和资料，成员在对话里选用，回答会参考这些内容。', 'Upload handbooks and documents. Members pick them in a chat and answers draw on them.'],
  ]],
  ['control', '管好费用和权限', 'Control cost and access', [
    ['席位随时加', 'Add seats when you need them', '续期或增加席位都在团队设置里完成，用兑换码[buy]或在线支付[/buy]。', 'Renew or add seats in team settings, with a code[buy] or online[/buy].', true],
    ['额度怎么分，自己定', 'Decide how limits are shared', '每位成员一份，或者合起来全队共用。用完后可以继续用团队额度，并给每位成员设月上限。', 'One set per member, or one pool for the team. Team credit can take over afterwards, with a monthly cap for each member.', true],
    ['功能和模型开关', 'Feature and model switches', '不想让团队用的功能或模型，可以单独关掉。', 'Turn off any feature or model the team should not use.'],
    ['用量和审计', 'Usage and audit', '按成员和模型看用量合计，查看审计日志，都能导出 CSV。', 'See usage by member and model, review the audit log, and export both as CSV.'],
  ]],
];

const TEAM_FAQ = [
  ['怎么开通团队套餐？', 'How do I start a team plan?', '登录后创建团队，在团队的“套餐与账单”里[code]输入兑换码[/code][buy]在线购买，或输入兑换码[/buy]。如果本站没有开放自助创建团队，请联系管理员。', 'Sign in, create a team, then open Plan &amp; billing in team settings and [code]enter a code[/code][buy]buy online or enter a code[/buy]. If this site does not let you create a team, ask the administrator.', true],
  ['席位怎么算？', 'How are seats counted?', '每位在用的成员占一个席位，对方接受邀请时才占用。续期时可以调整席位数，但不能少于现有成员数。', 'Each active member uses one seat, taken when they accept the invitation. You can change the number when you renew, but not below the members you have.', true],
  ['手机和电脑上都能用团队吗？', 'Does Team work on phones and computers?', '可以。网页版、Windows 和 Android 登录后都能切换到团队空间。用量、功能开关和审计要在网页版或 Windows 里管理。<span data-paid>在 Android 上开通、续费或加席位时，会打开网页完成。</span>', 'Yes. Sign in on the web, Windows or Android and switch to the team space. Usage, feature switches and the audit log are managed on the web or in the Windows app. <span data-paid>On Android, starting a plan, renewing or adding seats opens the web page.</span>'],
  ['会影响我的个人套餐吗？', 'Does it change my own plan?', '不会。个人空间和团队空间分开计算用量，可以随时切换。', 'No. Personal and team spaces count usage separately, and you can switch at any time.', true],
  ['团队管理员能看到我的私人对话吗？', 'Can team admins read my private chats?', '不能。他们看到的是用量数字，你没有共享的对话只有自己能打开。注意：团队项目里的新对话默认全队可见，可以随时收回。', 'No. They see usage numbers, and a chat you have not shared opens only for you. New chats inside a team project start out visible to the team, and you can change that at any time.'],
  ['套餐到期后，内容还在吗？', 'What happens when the plan ends?', '还在，成员仍然可以查看。要新建对话、共享或上传资料，需要先续期。', 'Everything stays and members can still read it. Renew to start new chats, share or upload again.', true],
];

/** 套餐页“团队”标签下的简短对比 */
const teamVs = c => {
  const rows = [
    ['谁能看到内容', 'Who sees your content', '只有自己', 'Only you', '默认只有自己，可以共享；团队项目里的新对话默认全队可见', 'You, until you share it. New chats in team projects are open to the whole team'],
    ['项目和助手', 'Projects and assistants', '自己用', 'For yourself', '可以共享给全队', 'Can be shared with the team'],
    ['知识库', 'Knowledge', '', '', '全队共用', 'Shared by the team'],
    ['成员和角色', 'Members and roles', '', '', '邀请成员，自定义角色', 'Invitations and custom roles'],
    ['用量额度', 'Usage limits', '自己一份', 'Your own set', '每席一份，也可以全队共用', 'One set per seat, or pooled'],
    ['用完之后', 'After the limits', '用自己的额外用量积分', 'Your own extra usage credits', '用团队额度，可设成员上限', 'Team credit, with caps per member'],
    ['用量和审计', 'Usage and audit', '看自己的用量', 'Your own usage', '全队合计，可导出 CSV', 'Whole team, export as CSV'],
  ];
  const none = `<span class="no">${c.t('没有', 'None')}</span>`;
  return `<div class="table"><table class="vs"><thead><tr><td></td><th scope="col"><b>${c.t('个人', 'Individual')}</b></th><th scope="col"><b>${c.t('团队', 'Team')}</b></th></tr></thead><tbody>${rows.map(([z, e, pz, pe, tz, te]) => `<tr><th scope="row">${c.t(z, e)}</th><td>${c.t(pz, pe) || none}</td><td>${c.t(tz, te)}</td></tr>`).join('')}</tbody></table></div>`;
};

const team = c => `
<section class="hero">
  <div class="wrap">
    <h1>${c.t('给一起<br>做事的人。', 'For people who<br>work together.')}</h1>
    <div class="hero-side">
      <p class="lead">${c.t('在 Lunaris 里给团队一个自己的空间：共享对话、项目和知识库，费用和权限由你们自己管。', 'Give your team its own space in Lunaris. Share chats, projects and knowledge, and manage cost and access yourselves.')}</p>
      <div class="row"><a class="btn" href="/app/" data-team-cta>${c.t('打开应用', 'Open the app')}</a><a class="btn quiet" href="#team-plans" data-team-on hidden>${c.t('看套餐', 'See the plan')}</a></div>
    </div>
    <div class="moon" aria-hidden="true"></div>
    ${shot(c, 'team-home', { cls: 'hero-shot', eager: true })}
  </div>
</section>
${TEAM_FEATURES.map(([id, zh, en, items]) => `
<section class="wrap feat" id="${id}" aria-labelledby="${id}-h">
  <h2 id="${id}-h">${c.t(zh, en)}</h2>
  <dl>${items.map(([a, b, dz, de, paid]) => `<div${paid ? ' data-paid' : ''}><dt>${c.t(a, b)}</dt><dd>${cond(c.t(dz, de))}</dd></div>`).join('')}</dl>
  ${id === 'control' ? `<div class="feat-shot" data-paid>${shot(c, 'team-usage', { brand: false })}</div>` : ''}
</section>`).join('')}
<section class="wrap team-buy" id="team-plans" aria-labelledby="team-plans-h">
  <div class="team-how" data-paid>
    <h2 id="team-plans-h">${c.t('按席位开通', 'Pay by the seat')}</h2>
    <ol data-team-on hidden>
      <li><b>${c.t('创建团队', 'Create a team')}</b><span>${c.t('起个名字，已经有团队的话直接选它。', 'Give it a name, or pick a team you already have.')}</span></li>
      <li><b>${c.t('开通套餐', 'Turn on the plan')}</b><span>${cond(c.t('[code]输入团队兑换码，马上生效。[/code][buy]选好席位数在线付款，或输入团队兑换码。[/buy]', '[code]Enter a team code. It works right away.[/code][buy]Choose the seats and pay online, or enter a team code.[/buy]'))}</span></li>
      <li><b>${c.t('邀请成员', 'Invite people')}</b><span>${c.t('发链接或按邮箱邀请，对方确认后加入。', 'Send a link or invite by email. They join once they accept.')}</span></li>
    </ol>
    <p>${c.t('只有自己用？', 'Just for yourself?')} <a class="link" href="${c.to('plans/')}">${c.t('看个人套餐', 'See individual plans')}</a></p>
  </div>
  <div data-team-plans aria-live="polite" aria-busy="true"></div>
  <noscript><p class="state">${c.t('团队套餐需要启用 JavaScript 才能显示。', 'Turn on JavaScript to see team plans.')}</p></noscript>
</section>
${faq(c, TEAM_FAQ, '')}
${closing(c)}`;

// ---------- 外壳 ----------

const help = ({t}) => `<section class="wrap guide"><small data-brand>Lunaris</small>
<h1>${t('有什么可以帮你？','How can we help?')}</h1>
<input type="search" data-help-search aria-label="${t('搜索帮助','Search help')}" placeholder="${t('搜索账号、付款、模型或团队…','Search accounts, payments, models or teams…')}">
<div class="help-chips" aria-label="${t('常见主题','Common topics')}">
  ${[
    [t('账号与登录','Account & sign-in'), t('验证码','verification')],
    [t('套餐与付款','Billing & plans'), t('付款','payment')],
    [t('模型与配额','Models & limits'), t('模型','model')],
    [t('团队协作','Teams'), t('团队','team')],
  ].map(([label, q]) => `<button type="button" class="help-chip" data-help-chip="${q}">${label}</button>`).join('')}
</div>
${[
[t('收不到登录验证码','Missing verification code'),t('检查垃圾邮件和邮箱拼写。若尚未验证邮箱，请先使用密码登录，在账户设置中完成验证。','Check spam and the spelling of your address. Sign in with your password to verify your email in account settings.')],
[t('如何开启两步验证（2FA）？','How do I enable two-factor authentication (2FA)?'),t('登录后进入「设置 → 账号 → 两步验证（2FA）」，绑定身份验证器并保存一次性备用恢复码即可。','Sign in and open Settings → Account → Two-factor authentication (2FA) to link an authenticator app and save backup codes.')],
[t('如何使用微信或 QQ 登录？','Sign in with WeChat or QQ'),t('先在网页版的账户设置里绑定。可用的登录方式由管理员配置。','Link your account in web settings first. Your administrator controls which providers are available.')],
[t('付款后没有到账','Payment is pending'),t('先在账单中核对订单状态。请勿重复付款，联系客服时提供订单号和付款时间，切勿发送密码或验证码。','Check billing before paying again. Give support the order number and time. Never send passwords or codes.')],
[t('模型为什么不能选择？','Why is a model unavailable?'),t('检查当前空间、套餐额度和管理员开放的模型。团队和个人空间的可用模型可能不同。','Check your workspace, plan limits and enabled models. Availability can vary by workspace.')],
[t('如何加入团队？','Join a team'),t('使用受邀邮箱登录并打开邀请链接，接受邀请后在头像菜单切换空间。','Sign in with the invited email, accept the invitation and switch workspaces in the profile menu.')]
].map(([q,a])=>`<details><summary>${q}</summary><p>${a}</p></details>`).join('')}
<p hidden data-no-help>${t('没有匹配的文章，请换个关键词或联系支持。','No results. Try another phrase or contact support.')}</p>
<div class="help-actions"><a class="btn" href="/app/?support=1" data-open-support>${t('联系在线客服','Contact support')}</a> <a class="btn quiet" data-link="supportUrl" hidden>${t('其他联系方式','Other contact options')}</a></div>
</section>
<div class="help-fab-wrap">
  <div class="help-drawer" data-help-drawer hidden role="dialog" aria-label="${t('在线支持对话','Support conversation')}">
    <div class="help-drawer-head">
      <div><b>${t('在线支持与客服','Support assistant')}</b><small>${t('先选择常见问题，随时可转人工客服','Pick a topic or switch to human support anytime')}</small></div>
      <button type="button" class="help-drawer-close" data-help-close aria-label="${t('关闭','Close')}">×</button>
    </div>
    <div class="help-drawer-quick">
      <button type="button" data-help-preset="${t('订单付款后未到账','Payment pending')}">${t('付款与到账','Billing & payment')}</button>
      <button type="button" data-help-preset="${t('账号登录或两步验证问题','Sign-in or 2FA issue')}">${t('账号与 2FA','Account & 2FA')}</button>
      <button type="button" data-help-preset="${t('模型额度与订阅升级','Plan & usage limits')}">${t('订阅与额度','Plan & limits')}</button>
      <button type="button" data-help-preset="${t('需要人工客服协助','Need human support')}">${t('转人工客服','Human agent')}</button>
    </div>
    <div class="help-drawer-body" data-help-frame-box>
      <p class="help-drawer-hint">${t('点击下方按钮或选择一个主题，立即开启对话式客服。','Choose a topic above or open the live support conversation below.')}</p>
      <a class="btn" href="/app/?support=1">${t('在新窗口打开客服','Open support in app')}</a>
    </div>
  </div>
  <button type="button" class="help-fab" data-help-bubble aria-expanded="false" aria-label="${t('打开在线客服','Open support chat')}">
    <svg viewBox="0 0 24 24" width="26" height="26" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>
    <span>${t('在线客服','Support')}</span>
  </button>
</div>`;
export const PAGES = [
  {id:'help',path:'help/',title:['帮助中心','Help center'],desc:['查找答案或联系客服','Find answers or contact support'],body:help},
  ...[['terms','用户协议','Terms of use'],['privacy','隐私政策','Privacy policy']].map(([id,zh,en])=>({id,path:id+'/',title:[zh,en],desc:[zh,en],body:({t})=>`<article class="wrap guide"><h1>${t(zh,en)}</h1><p data-policy>${t('正在读取，若无法显示请联系运营方。','Loading. Contact the operator if unavailable.')}</p></article>`})),
  { id: 'home', path: '', body: home, title: ['Lunaris · 从提问做到成品的 AI 工作台', 'Lunaris · One desk, from question to finished work'], desc: ['在 Lunaris 里提问、查资料、写文档、做网页、改代码、Live 语音与 Live2D 互动。网页、Windows、macOS、Android 用同一个账号。', 'Ask, research, write, build pages, fix code and chat live with Live2D in Lunaris. One account for web, Windows, macOS and Android.'] },
  { id: 'features', path: 'features/', body: features, title: ['功能 · Lunaris', 'Features · Lunaris'], desc: ['Live 实时语音与 Live2D、联网搜索、产物、项目、记忆、定时任务、Code 会话和连接器。', 'Live voice &amp; Live2D, web search, artifacts, projects, memory, scheduled tasks, code sessions and connectors.'] },
  { id: 'plans', path: 'plans/', body: plans, title: ['套餐与价格 · Lunaris', 'Plans and prices · Lunaris'], desc: ['查看 Lunaris 的套餐、价格和逐项对比。', 'Plans, prices and a detailed comparison for Lunaris.'] },
  { id: 'download', path: 'download/', body: download, title: ['下载 · Lunaris', 'Download · Lunaris'], desc: ['下载 Lunaris 的 Windows、macOS 与 Android 客户端，或直接打开网页版。', 'Get Lunaris for Windows, macOS and Android, or open it on the web.'] },
  { id: 'team', path: 'team/', body: team, title: ['团队 · Lunaris', 'Team · Lunaris'], desc: ['在 Lunaris 里给团队一个自己的空间：共享对话、项目和知识库，按席位计费。', 'A space for your team in Lunaris: shared chats, projects and knowledge, billed per seat.'] },
];

// 首屏前执行：主题、上次记住的品牌色，以及按语言偏好跳到对应版本（与应用共用 lx.lang / lx.theme）
const HEAD = `(function(){var d=document.documentElement,g=function(k){try{return localStorage.getItem(k)}catch(e){return null}};var t=g('lx.theme');if(t!=='light'&&t!=='dark')t=matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';d.dataset.theme=t;var a=g('lx.site.accent');if(/^#[0-9a-f]{3,8}$/i.test(a||''))d.style.setProperty('--moon',a);var pick=function(){var list=(navigator.languages&&navigator.languages.length?navigator.languages:[navigator.language]).filter(Boolean);for(var i=0;i<list.length;i++){var x=String(list[i]).toLowerCase();if(x==='zh'||x.indexOf('zh-')===0||x.indexOf('zh_')===0)return 'zh';if(/^(en|ja|ko|fr|de|es)\\b/.test(x))return 'en';}return 'en';};var raw=g('lx.lang');var want=(!raw||raw==='system')?pick():(/^zh\\b/i.test(raw)?'zh':'en');if(d.lang==='zh-CN'&&want==='en')location.replace('/en'+location.pathname+location.search+location.hash);else if(d.lang==='en'&&want==='zh'){var p=location.pathname.replace(/^\\/en(?=\\/|$)/,'')||'/';location.replace(p+location.search+location.hash);}d.classList.add('js')})()`;

export function renderPage(page, lang, asset) {
  const t = (zh, en) => (lang === 'zh' ? zh : en);
  const root = lang === 'zh' ? '/' : '/en/';
  const c = { t, lang, asset, to: p => root + p };
  const i = lang === 'zh' ? 0 : 1;
  const esc = s => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;');
  const nav = [['features', '功能', 'Features'], ['plans', '套餐', 'Plans'], ['team', '团队', 'Team'], ['download', '下载', 'Download'], ['help','帮助','Help']]
    .map(([id, zh, en]) => `<a href="${c.to(id + '/')}"${page.id === id ? ' aria-current="page"' : ''}${id === 'team' ? ' data-team-link hidden' : ''}>${t(zh, en)}</a>`).join('');
  return `<!doctype html>
<html lang="${lang === 'zh' ? 'zh-CN' : 'en'}" data-page="${page.id}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>${page.title[i]}</title>
<meta name="description" content="${esc(page.desc[i])}">
<meta name="color-scheme" content="light dark">
<meta property="og:type" content="website">
<meta property="og:site_name" content="Lunaris">
<meta property="og:title" content="${esc(page.title[i])}">
<meta property="og:description" content="${esc(page.desc[i])}">
<link rel="alternate" hreflang="zh-CN" href="/${page.path}">
<link rel="alternate" hreflang="en" href="/en/${page.path}">
<link rel="icon" href="${asset('mark.svg')}" type="image/svg+xml" data-favicon>
<script>${HEAD}</script>
<link rel="preload" href="${asset('inter.woff2')}" as="font" type="font/woff2" crossorigin>
<link rel="stylesheet" href="${asset('site.css')}">
<script src="${asset('site.js')}" defer></script>
</head>
<body>
<a class="skip" href="#main">${t('跳到正文', 'Skip to content')}</a>
<header class="bar">
  <div class="wrap">
    <a class="brand" href="${root}"><img src="${asset('mark.svg')}" width="28" height="28" alt="" data-logo><span data-brand>Lunaris</span></a>
    <nav class="bar-nav" id="nav" aria-label="${t('主导航', 'Main')}">${nav}</nav>
    <div class="bar-end">
      <a class="tool" href="${lang === 'zh' ? '/en/' : '/'}${page.path}" data-lang="${lang === 'zh' ? 'en' : 'zh-CN'}" lang="${lang === 'zh' ? 'en' : 'zh-CN'}">${lang === 'zh' ? 'EN' : '中文'}</a>
      <button class="tool" type="button" data-theme-toggle aria-label="${t('切换深浅色', 'Switch light or dark')}"><svg class="i" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.6"/><path class="fill" d="M8 2.4a5.6 5.6 0 0 1 0 11.2z"/></svg></button>
      <a class="btn small" href="/app/">${t('打开应用', 'Open app')}</a>
      <button class="tool menu" type="button" data-menu aria-expanded="false" aria-controls="nav" aria-label="${t('菜单', 'Menu')}"><svg class="i" viewBox="0 0 16 16" aria-hidden="true"><path d="M2.5 5.5h11M2.5 10.5h11"/></svg></button>
    </div>
  </div>
</header>
<main id="main">${page.body(c)}
</main>
<footer class="foot">
  <div class="wrap">
    <div><b data-brand>Lunaris</b><p data-tagline>${t('从提问做到成品。', 'From question to finished work.')}</p></div>
    <nav aria-label="${t('页脚', 'Footer')}">${nav}<a href="/app/">${t('登录', 'Sign in')}</a><a data-link="docsUrl" hidden>${t('文档', 'Docs')}</a><a data-link="communityUrl" hidden>${t('社区', 'Community')}</a><a data-link="supportUrl" hidden>${t('联系我们', 'Contact')}</a><button class="foot-theme" type="button" data-theme-toggle>${t('切换深浅色', 'Light or dark')}</button></nav>
    <p class="legal"><span data-copyright></span><span data-icp></span> <span data-police></span> <a href="${c.to('terms/')}">${t('用户协议','Terms')}</a> · <a href="${c.to('privacy/')}">${t('隐私政策','Privacy')}</a></p>
  </div>
</footer>
</body>
</html>
`;
}
