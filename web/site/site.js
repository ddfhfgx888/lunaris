// 官网脚本：主题、菜单、标签页，以及从公开接口读取品牌、套餐和下载。
// 套餐和价格不写死、不缓存：读不到就如实说明并给出重试，不显示旧价格。
(() => {
  'use strict';
  const root = document.documentElement;
  const en = root.lang === 'en';
  const t = (zh, e) => (en ? e : zh);
  const lang = en ? 'en' : 'zh';
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const store = (k, v) => { try { if (v) localStorage.setItem(k, v); else localStorage.removeItem(k); } catch { /* 无痕模式 */ } };

  /** 建元素：文字一律走 textContent，后台填的内容不会被当成 HTML。 */
  const h = (tag, attrs, ...kids) => {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) if (v !== undefined && v !== false && v !== null) el.setAttribute(k, v === true ? '' : v);
    el.append(...kids.flat(Infinity).filter(k => k !== undefined && k !== null && k !== false));
    return el;
  };
  const icon = d => {
    const ns = 'http://www.w3.org/2000/svg', s = document.createElementNS(ns, 'svg'), p = document.createElementNS(ns, 'path');
    s.setAttribute('viewBox', '0 0 16 16'); s.setAttribute('class', 'i'); s.setAttribute('aria-hidden', 'true'); p.setAttribute('d', d); s.append(p);
    return s;
  };
  const CHECK = 'M3.2 8.6 6.4 11.8 12.8 4.6', ARROW = 'M3 8h10M9 4l4 4-4 4', DASH = 'M5 8h6';
  const safe = u => (typeof u === 'string' && /^(https?:\/\/|mailto:|\/(?!\/))/i.test(u) ? u : '');

  const get = async path => {
    const ctl = new AbortController(), timer = setTimeout(() => ctl.abort(), 12000);
    try {
      const r = await fetch('/api/v1' + path, { signal: ctl.signal, cache: 'no-store', credentials: 'omit', headers: { 'Accept-Language': root.lang } });
      if (!r.ok) throw new Error(String(r.status));
      return await r.json();
    } finally { clearTimeout(timer); }
  };

  const failed = (title, text, retry) => {
    const b = h('button', { type: 'button', class: 'btn' }, t('重试', 'Try again'));
    b.addEventListener('click', retry);
    return h('div', { class: 'state', role: 'alert' }, h('div', {}, h('h3', {}, title), h('p', {}, text)), b);
  };
  const fill = (el, ...kids) => { el.replaceChildren(...kids); el.setAttribute('aria-busy', 'false'); };

  // ---------- 外壳 ----------

  for (const b of $$('[data-theme-toggle]')) b.addEventListener('click', () => {
    const next = root.dataset.theme === 'dark' ? 'light' : 'dark';
    root.dataset.theme = next; store('lx.theme', next);
  });
  for (const a of $$('[data-lang]')) a.addEventListener('click', () => { store('lx.lang', a.dataset.lang); a.hash = location.hash; });

  const menu = $('[data-menu]');
  const setMenu = on => { root.classList.toggle('menu-open', on); menu.setAttribute('aria-expanded', String(on)); };
  menu.addEventListener('click', () => setMenu(!root.classList.contains('menu-open')));
  addEventListener('keydown', e => { if (e.key === 'Escape' && root.classList.contains('menu-open')) { setMenu(false); menu.focus(); } });
  document.addEventListener('click', e => { if (root.classList.contains('menu-open') && !e.target.closest('.bar')) setMenu(false); });

  const onScroll = () => $('.bar').style.setProperty('--scrolled', scrollY > 8 ? 1 : 0);
  addEventListener('scroll', onScroll, { passive: true }); onScroll();

  for (const box of $$('[data-tabs]')) {
    const tabs = $$('[role=tab]', box);
    const pick = (tab, focus) => {
      for (const x of tabs) {
        const on = x === tab;
        x.setAttribute('aria-selected', String(on)); x.tabIndex = on ? 0 : -1;
        document.getElementById(x.getAttribute('aria-controls')).hidden = !on;
      }
      if (focus) tab.focus();
    };
    const wide = matchMedia('(min-width: 861px)');
    const orient = () => $('[role=tablist]', box).setAttribute('aria-orientation', wide.matches ? 'vertical' : 'horizontal');
    wide.addEventListener('change', orient); orient();
    tabs.forEach((tab, i) => {
      tab.addEventListener('click', () => pick(tab));
      tab.addEventListener('keydown', e => {
        const to = { ArrowRight: i + 1, ArrowDown: i + 1, ArrowLeft: i - 1, ArrowUp: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
        if (to === undefined) return;
        e.preventDefault(); pick(tabs[(to + tabs.length) % tabs.length], true);
      });
    });
  }

  // ---------- 品牌 ----------

  const helpSearch = $('[data-help-search]');
  const filterHelp = q => {
    const query = (q || '').trim().toLowerCase();
    let found = false;
    for (const item of $$('.guide details')) {
      item.hidden = !item.textContent.toLowerCase().includes(query);
      if (!item.hidden) found = true;
    }
    const empty = $('[data-no-help]');
    if (empty) empty.hidden = found;
  };
  helpSearch?.addEventListener('input', e => filterHelp(e.target.value));
  for (const chip of $$('[data-help-chip]')) chip.addEventListener('click', () => {
    if (!helpSearch) return;
    helpSearch.value = chip.dataset.helpChip || '';
    filterHelp(helpSearch.value);
    helpSearch.focus();
  });
  const helpBubble = $('[data-help-bubble]');
  const helpDrawer = $('[data-help-drawer]');
  const helpFrameBox = $('[data-help-frame-box]');
  let helpFrameLoaded = false;
  const openHelpDrawer = on => {
    if (!helpDrawer || !helpBubble) return;
    helpDrawer.hidden = !on;
    helpBubble.setAttribute('aria-expanded', String(on));
    if (on && helpFrameBox && !helpFrameLoaded) {
      helpFrameLoaded = true;
      const frame = h('iframe', {
        src: '/app/?support=1&embed=1',
        title: t('在线客服对话', 'Support chat'),
        class: 'help-drawer-frame',
        loading: 'lazy',
      });
      helpFrameBox.replaceChildren(frame);
    }
  };
  helpBubble?.addEventListener('click', () => openHelpDrawer(helpDrawer?.hidden !== false));
  $('[data-help-close]')?.addEventListener('click', () => openHelpDrawer(false));
  $('[data-open-support]')?.addEventListener('click', e => {
    if (!helpDrawer) return;
    e.preventDefault();
    openHelpDrawer(true);
  });
  for (const preset of $$('[data-help-preset]')) preset.addEventListener('click', () => openHelpDrawer(true));
  get('/branding').then(b => {
    const policy=$('[data-policy]');
    if(policy){
      const template=root.dataset.page==='terms'
        ? b.termsText || t('本服务由 {operator} 提供，适用地区为 {jurisdiction}。请保管好账户凭证，仅上传有权使用的内容。请核实模型输出后再使用。付费前请核对结算页的价格、额度和服务期限。\n\n如需申诉、退款或注销账户，请联系 {contact}。', 'The operator is {operator}. Applicable jurisdiction: {jurisdiction}. Protect your credentials and upload only content you have permission to use. Verify model responses before relying on them. Check the price, limits and service term before payment. For appeals, refunds or account closure, contact {contact}.')
        : b.privacyText || t('{operator} 处理账户信息用于登录和安全验证，处理对话、附件及语音用于响应你的请求，处理订单和用量用于结算。\n\n第三方服务与用途\n{processors}\n\n保留与删除\n{retention}\n\n如需访问、更正或删除个人信息，请联系 {contact}。', '{operator} processes account information for sign-in and verification, messages, files and audio to respond to requests, and orders and usage for billing.\n\nThird parties and purposes\n{processors}\n\nRetention and deletion\n{retention}\n\nContact {contact} to request access, correction or deletion.');
      policy.textContent=template.replace(/\{(operator|jurisdiction|contact|processors|retention)\}/g,(_,k)=>b[k]||t('〔运营方尚未填写〕','[Not provided by the operator]'));
    }
    const name = (b.name || '').trim();
    if (name) for (const el of $$('[data-brand]')) el.textContent = name;
    if (b.tagline) for (const el of $$('[data-tagline]')) el.textContent = b.tagline;
    const ok = /^#[0-9a-f]{3,8}$/i.test(b.accent || '');
    if (ok) root.style.setProperty('--moon', b.accent); else root.style.removeProperty('--moon');
    store('lx.site.accent', ok ? b.accent : '');
    const logo = () => safe(root.dataset.theme === 'dark' && b.logoDarkUrl || b.logoUrl);
    const paint = () => { if (logo()) for (const el of $$('[data-logo]')) el.src = logo(); };
    paint(); new MutationObserver(paint).observe(root, { attributes: true, attributeFilter: ['data-theme'] });
    if (safe(b.faviconUrl)) { const f = $('[data-favicon]'); f.removeAttribute('type'); f.href = b.faviconUrl; }
    for (const el of $$('[data-link]')) { const u = safe(b[el.dataset.link]); if (u) { el.href = u; el.hidden = false; } }
    if (b.copyright) $('[data-copyright]').textContent = b.copyright;
    if (b.policeFiling) $('[data-police]').append(h('a',{href:'https://beian.mps.gov.cn/#/query/webSearch?code='+encodeURIComponent(b.policeFiling.replace(/\D/g,'')),rel:'noopener'},b.policeFiling));
    if (b.icp) $('[data-icp]').append(h('a', { href: 'https://beian.miit.gov.cn/', rel: 'noopener' }, b.icp));
  }).catch(() => { /* 保留页面里已有的品牌名 */ });

  // ---------- 套餐 ----------

  const text = o => (o && (o[lang] || o.zh || o.en)) || '';
  const list = o => (o && (o[lang]?.length ? o[lang] : o.zh?.length ? o.zh : o.en)) || [];
  const PERIOD = { month: t('月', 'month'), year: t('年', 'year') };
  const money = p => (p.symbol || '') + new Intl.NumberFormat(root.lang, { minimumFractionDigits: Number.isInteger(p.amount) ? 0 : 2, maximumFractionDigits: 2 }).format(p.amount) + (p.symbol ? '' : ' ' + (p.currency || ''));
  let data = null, period = 'month', who = 'personal';

  const priceOf = plan => plan.prices.find(p => p.period === period) || plan.prices[0];
  const priceView = plan => {
    const p = plan.priceKind === 'amount' && priceOf(plan);
    if (plan.priceKind === 'free') return { main: t('免费', 'Free'), word: true };
    if (!p) return { main: t('价格请咨询', 'Ask for a price'), word: true };
    return { main: money(p), per: `/ ${plan.perSeat ? t('席位 / ', 'seat / ') : ''}${PERIOD[p.period] || p.period}` };
  };
  const seats = plan => {
    if (!plan.seatMin && !plan.seatMax) return '';
    if (plan.seatMin && plan.seatMax) return plan.seatMin === plan.seatMax ? t(`${plan.seatMin} 个席位`, `${plan.seatMin} seats`) : t(`${plan.seatMin} 到 ${plan.seatMax} 个席位`, `${plan.seatMin} to ${plan.seatMax} seats`);
    return plan.seatMin ? t(`${plan.seatMin} 个席位起`, `From ${plan.seatMin} seats`) : t(`最多 ${plan.seatMax} 个席位`, `Up to ${plan.seatMax} seats`);
  };
  const action = (plan, short) => {
    const url = plan.cta.action === 'contact' && !plan.cta.url ? '' : safe(plan.cta.url);
    if (!url) return h('p', { class: 'plain' }, t('请联系本站管理员', 'Contact the site administrator'));
    const closed = data.registration === 'closed';
    const label = text(plan.cta.label) || {
      start: closed ? t('登录使用', 'Sign in') : t('开始使用', 'Get started'),
      buy: plan.perSeat ? t('在应用里开通', 'Set up in the app') : t('购买', 'Buy') + (short ? '' : ' ' + text(plan.name)),
      redeem: short ? t('去兑换', 'Redeem') : t('用兑换码开通', 'Activate with a code'),
      team: short ? t('去开通', 'Set up') : t('在应用里开通', 'Set up in the app'),
      contact: t('联系我们', 'Contact us'),
    }[plan.cta.action];
    return h('a', { class: 'btn' + (plan.highlight ? '' : ' quiet'), href: url, 'aria-label': `${label}${label.includes(text(plan.name)) ? '' : t('：', ': ') + text(plan.name)}`, rel: /^https?:/.test(url) ? 'noopener' : undefined }, label);
  };

  const bullet = s => (/[：:]$/.test(s) ? h('li', { class: 'lead-in' }, s) : h('li', {}, icon(CHECK), h('span', {}, s)));
  const card = plan => {
    const p = priceView(plan), items = list(plan.features), cut = items.length > 9 ? 8 : items.length;
    return h('article', { class: 'card' + (plan.highlight ? ' pick' : '') },
      h('h3', {}, text(plan.name), text(plan.badge) && h('span', { class: 'badge' }, text(plan.badge))),
      h('p', { class: 'tag' }, text(plan.tagline)),
      h('p', { class: 'price' }, h('b', { class: p.word && 'word' }, p.main), p.per && h('small', { class: 'per' }, p.per), seats(plan) && h('span', {}, seats(plan))),
      h('div', {}, action(plan)),
      h('div', {}, h('ul', {}, items.slice(0, cut).map(bullet)),
        cut < items.length && h('details', {}, h('summary', {}, t(`另外 ${items.length - cut} 项`, `${items.length - cut} more`)), h('ul', {}, items.slice(cut).map(bullet)))));
  };
  const cards = plans => {
    const n = plans.length, cols = n <= 4 ? n : n <= 6 ? 3 : 4;
    return h('div', { class: 'cards', 'data-n': n, style: `--cols:${cols}` }, plans.map(card));
  };

  const LEVEL = {
    models: [t('可用模型', 'Models'), { basic: t('基础档', 'Basic'), standard: t('基础档与主力档', 'Basic and standard'), all: t('全部', 'All'), selected: t('指定的模型', 'Selected models') }],
    images: [t('图片生成', 'Images'), { none: '', basic: t('基础图片', 'Basic'), all: t('基础与高级图片', 'Basic and advanced') }],
  };
  const GROUPS = [
    [t('模型与图片', 'Models and images'), ['models', 'images', ['videoGen', '视频生成', 'Video generation']]],
    [t('提问与查证', 'Ask and verify'), [['webSearch', '联网搜索', 'Web search'], ['research', '深度研究', 'Deep research'], ['transcribe', '语音听写', 'Dictation'], ['speech', '朗读', 'Read-aloud']]],
    [t('长期推进', 'Keep it going'), [['memory', '记忆', 'Memory'], ['scheduledTasks', '定时任务', 'Scheduled tasks'], ['artifactShare', '分享产物', 'Artifact sharing'], ['skills', '技能', 'Skills']]],
    [t('代码与工具', 'Code and tools'), [['code', 'Code 会话', 'Code sessions'], ['sandbox', '云端沙箱', 'Cloud sandbox'], ['mcp', 'MCP 连接器', 'MCP connectors'], ['remoteControl', '连接自己的电脑', 'Connect your own computer'], ['apiAccess', 'API 密钥', 'API keys']]],
  ];
  const yes = () => [icon(CHECK), h('span', { class: 'sr' }, t('包含', 'Included'))];
  const no = () => { const i = icon(DASH); i.classList.add('no'); return [i, h('span', { class: 'sr' }, t('不包含', 'Not included'))]; };
  const compare = plans => {
    const body = GROUPS.map(([title, rows]) => {
      const trs = rows.map(r => {
        if (typeof r === 'string') {
          const [label, names] = LEVEL[r];
          if (plans.every(p => !names[p[r]])) return null;
          return h('tr', {}, h('th', { scope: 'row' }, label), plans.map(p => h('td', {}, names[p[r]] || no())));
        }
        const [key, zh, e] = r;
        if (!plans.some(p => p.includes[key])) return null; // 哪一档都没有的功能不列出来
        return h('tr', {}, h('th', { scope: 'row' }, t(zh, e)), plans.map(p => h('td', {}, p.includes[key] ? yes() : no())));
      }).filter(Boolean);
      return trs.length && [h('tr', { class: 'group' }, h('th', { scope: 'colgroup', colspan: plans.length + 1 }, title)), ...trs];
    });
    const box = h('div', { class: 'table', tabindex: 0, role: 'region', 'aria-label': t('套餐逐项对比，可左右滚动', 'Plan comparison, scrolls sideways') },
      h('table', { style: `--n:${plans.length}` },
        h('thead', {}, h('tr', {}, h('td', {}), plans.map(p => { const v = priceView(p); return h('th', { scope: 'col' }, h('b', {}, text(p.name)), h('span', {}, v.main, v.per && ' ' + v.per), action(p, true)); }))),
        h('tbody', {}, body)));
    return box;
  };

  const seg = (label, options, value, set) => h('div', { class: 'seg', role: 'group', 'aria-label': label }, options.map(([v, name]) => {
    const b = h('button', { type: 'button', 'aria-pressed': String(v === value) }, name);
    b.addEventListener('click', () => { set(v); $$('button', $('[data-plan-switches]')).find(x => x.textContent === name)?.focus(); });
    return b;
  }));

  const nothing = () => (data.billingEnabled
    ? h('div', { class: 'state' }, h('div', {}, h('h3', {}, t('套餐还没有公布', 'No plans published yet')), h('p', {}, t('想了解怎么开通，请联系本站管理员。', 'Ask the site administrator how to get access.'))), safe(data.contactUrl) && h('a', { class: 'btn', href: data.contactUrl }, t('联系我们', 'Contact us')))
    : h('div', { class: 'state' }, h('div', {}, h('h3', {}, t('这里不分套餐', 'There are no plans here')), h('p', {}, t('本站没有开启套餐计费，登录后就能使用。', 'This site does not use paid plans. Sign in and start.'))), h('a', { class: 'btn', href: '/app/' }, t('打开应用', 'Open the app'))));

  const renderPlans = () => {
    const team = data.plans.filter(p => p.audience === 'team'), personal = data.plans.filter(p => p.audience !== 'team');
    const teamOn = data.billingEnabled && team.length > 0;
    for (const a of $$('[data-team-link]')) a.hidden = !teamOn;

    const reg = $('[data-registration]');
    if (reg) reg.textContent = { closed: t('本站目前不开放注册，已有账号可以直接登录。', 'Sign-up is closed. Existing accounts can sign in.'), invite_only: t('注册需要邀请码。', 'You need an invite code to sign up.'), approval: t('注册后需要管理员审核。', 'An administrator approves new accounts.') }[data.registration] || '';

    const teaser = $('[data-plan-list]');
    if (teaser) fill(teaser, ...(data.plans.length ? data.plans.map(p => { const v = priceView(p); return h('a', { class: 'plan-line', href: (en ? '/en' : '') + (p.audience === 'team' ? '/team/' : '/plans/') }, h('h3', {}, text(p.name)), h('p', {}, text(p.tagline)), h('span', { class: 'cost' }, v.main, v.per && h('small', {}, ' ' + v.per)), icon(ARROW)); }) : [nothing()]));

    // 团队页：在线购买的说法只在真的能买时出现；没有计费时不提套餐、席位和额度
    const buyable = teamOn && team.some(p => p.cta.action === 'buy');
    for (const el of $$('[data-buy]')) el.hidden = (el.dataset.buy === 'yes') !== buyable;
    for (const el of $$('[data-paid]')) el.hidden = !data.billingEnabled;
    for (const el of $$('[data-team-on]')) el.hidden = !teamOn;
    const cta = $('[data-team-cta]');
    if (cta && teamOn) { const lead = team.find(p => p.cta.action !== 'contact') || team[0]; if (safe(lead.cta.url) && lead.cta.action !== 'contact') { cta.href = lead.cta.url; cta.textContent = text(lead.cta.label) || t('在应用里开通', 'Set up in the app'); } }
    const teamBox = $('[data-team-plans]');
    if (teamBox) fill(teamBox, teamOn ? cards(team) : !data.billingEnabled ? nothing() : h('div', { class: 'state' }, h('div', {}, h('h3', {}, t('本站还没有团队套餐', 'No team plans here yet')), h('p', {}, safe(data.contactUrl) ? t('有团队使用的需要，可以先联系我们。', 'Get in touch if your team needs one.') : t('有团队使用的需要，请联系本站管理员。', 'Ask the site administrator if your team needs one.'))), safe(data.contactUrl) && h('a', { class: 'btn', href: data.contactUrl }, t('联系我们', 'Contact us'))));

    const box = $('[data-plans]');
    if (!box) return;
    if (!teamOn) who = 'personal'; else if (!personal.length) who = 'team';
    let shown = who === 'team' ? team : personal;
    const periods = [...new Set(shown.flatMap(p => p.prices.map(x => x.period)))].sort((a, b) => ['month', 'year'].indexOf(a) - ['month', 'year'].indexOf(b));
    if (periods.length && !periods.includes(period)) period = periods[0];
    if (periods.length > 1) shown = shown.filter(p => !p.prices.length || p.prices.some(x => x.period === period)); // 一个套餐只有一种周期时，只列当前周期的
    $('[data-plan-switches]').replaceChildren(...[
      teamOn && personal.length && seg(t('套餐类型', 'Plan type'), [['personal', t('个人', 'Individual')], ['team', t('团队', 'Team')]], who, v => { who = v; history.replaceState(null, '', v === 'team' ? '#team' : location.pathname); renderPlans(); }),
      periods.length > 1 && seg(t('付款周期', 'Billing period'), periods.map(p => [p, t('按' + PERIOD[p], p === 'month' ? 'Monthly' : 'Yearly')]), period, v => { period = v; renderPlans(); }),
    ].filter(Boolean));
    const cmp = $('[data-compare]'), steps = $('[data-steps]');
    $('[data-faq]').hidden = who === 'team';
    for (const el of $$('[data-team-tab]')) el.hidden = who !== 'team';
    if (!shown.length) { fill(box, nothing()); cmp.hidden = steps.hidden = true; return; }
    fill(box, cards(shown), h('p', { class: 'fine' }, t('价格和内容由本站运营方设置，以开通时应用内显示的为准。', 'Set by the operator of this site. The details shown in the app when you sign up apply.')));
    cmp.hidden = shown.length < 2;
    $('[data-compare-body]').replaceChildren(shown.length < 2 ? '' : compare(shown));
    steps.hidden = !shown.some(p => p.cta.action === 'redeem' && p.cta.url.startsWith('/app/#settings/billing:redeem'));
    if (location.hash === '#compare' && !renderPlans.done && !cmp.hidden) cmp.scrollIntoView();
    renderPlans.done = true;
  };

  const loadPlans = async () => {
    const boxes = $$('[data-plans], [data-team-plans], [data-plan-list]');
    for (const el of boxes) {
      el.setAttribute('aria-busy', 'true');
      el.replaceChildren(h('p', { class: 'sr' }, t('正在读取套餐', 'Loading plans')), h('div', { class: 'cards', 'aria-hidden': 'true', style: '--cols:3' }, [1, 2, 3].map(() => h('div', { class: 'card skel' }, h('i'), h('i'), h('i'), h('i'), h('i')))));
    }
    try {
      const d = await get('/site/plans');
      if (!Array.isArray(d.plans)) throw new Error('format');
      data = d; if (location.hash === '#team') who = 'team';
      renderPlans();
    } catch {
      data = null;
      for (const el of boxes) fill(el, failed(t('暂时读不到套餐', 'Plans are not available right now'), t('这里不显示旧价格。可以重试，或登录应用后在“设置 → 套餐与账单”里查看。', 'We do not show old prices. Try again, or see Settings → Plan & billing in the app.'), loadPlans));
      $('[data-plan-switches]')?.replaceChildren(); $('[data-faq]')?.removeAttribute('hidden');
      for (const el of $$('[data-team-tab], [data-team-on]')) el.hidden = true;
      for (const el of $$('[data-compare], [data-steps]')) el.hidden = true;
    }
  };
  loadPlans();

  // ---------- 下载 ----------

  const dl = $('[data-downloads]');
  const PLATFORM = { windows: ['Windows', t('桌面客户端', 'Desktop app')], macos: ['macOS', t('桌面客户端', 'Desktop app')], android: ['Android', t('手机客户端', 'Phone app')] };
  const size = n => (n > 0 ? `${(n / 1048576).toFixed(n < 10485760 ? 1 : 0)} MB` : '');
  const ua = navigator.userAgent, mine = /Android/i.test(ua) ? 'android' : /Windows/i.test(ua) ? 'windows' : /Mac OS X/i.test(ua) && !/iPhone|iPad/i.test(ua) ? 'macos' : '';
  const loadDownloads = async () => {
    dl.setAttribute('aria-busy', 'true');
    try {
      const clients = (await get('/downloads')).clients.filter(c => PLATFORM[c.platform]);
      const rows = ['windows', 'android'].filter(p => !clients.some(c => c.platform === p)).map(platform => ({ platform }));
      const all = [...clients, ...rows].sort((a, b) => (b.platform === mine) - (a.platform === mine));
      $('[data-dl-help]').hidden = !clients.length;
      fill(dl, ...all.map(c => {
        const [name, kind] = PLATFORM[c.platform], files = c.variants?.length ? c.variants : c.url ? [c] : [];
        const meta = [kind, c.version && t(`版本 ${c.version}`, `Version ${c.version}`), size(c.size)].filter(Boolean).join(t('，', ', '));
        return h('div', { class: 'dl-row' },
          h('div', {}, h('h2', {}, name, c.platform === mine && h('span', { class: 'badge' }, t('当前系统', 'Your system'))), h('p', {}, files.length ? meta : t('本站还没有提供安装包，可以先用网页版。', 'No installer on this site yet. The web version works in the meantime.')),
            c.platform === 'android' && c.notes && h('p', {}, c.notes),
            files.some(f => f.sha256) && h('details', {}, h('summary', {}, 'SHA-256'), files.filter(f => f.sha256).map(f => h('p', {}, h('code', {}, (files.length > 1 ? f.arch + '  ' : '') + f.sha256))))),
          h('div', { class: 'row' }, files.map(f => safe(f.url) && h('a', { class: 'btn' + (c.platform === mine ? '' : ' quiet'), href: f.url }, t('下载', 'Download') + (files.length > 1 ? ` ${f.arch === 'arm64' ? 'Apple Silicon' : 'Intel'}` : ''), h('span', { class: 'sr' }, ' ' + name)))));
      }));
    } catch {
      fill(dl, failed(t('暂时读不到下载信息', 'Downloads are not available right now'), t('网页版不受影响。', 'The web version still works.'), loadDownloads));
    }
  };
  const cliCmd = $('[data-cli-cmd]');
  if (cliCmd && location.origin.startsWith('http')) {
    cliCmd.textContent = `curl -fsSL ${location.origin}/install.sh | sh && "$HOME/.local/bin/lunaris"`;
  }
  const cliWin = $('[data-cli-win]');
  if (cliWin && location.origin.startsWith('http')) {
    cliWin.textContent = `irm ${location.origin}/install.ps1 | iex`;
  }
  if (dl) loadDownloads();
})();
