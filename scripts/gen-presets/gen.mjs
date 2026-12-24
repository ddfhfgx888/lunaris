#!/usr/bin/env node
// 生成模型预设库 server/internal/httpapi/presets/*.json
//
// 用法见同目录 README.md。只读事实数据（模型名、上下文长度、最大输出、能力、输入模态、思考控制方式），
// 按我们自己的结构重新组织；不拷贝任何参考项目的代码、文件结构或注释。
//
//   node scripts/gen-presets/gen.mjs [--fetch] [--cache DIR] [--refs DIR] [--out DIR] [--date YYYY-MM-DD]
//
// 数据来源（优先级从高到低）：
//   1. seed/*.json            我们自己整理的规则（正则、思考档位写法、采样范围、必要的手工校正）
//   2. cherry-studio facts    references/cherry-studio/packages/provider-registry/data/models.json（AGPL，仅事实）
//   3. models.dev             缓存目录 modelsdev.json
//   4. litellm                缓存目录 litellm.json
//   5. openrouter             缓存目录 openrouter.json
//   6. lobe-chat facts        references/lobe-chat/packages/model-bank/src/aiModels/*.ts（仅事实）
// 缓存文件缺失且带 --fetch 时联网下载；没有 --fetch 也没有缓存则跳过该来源。
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const repo = path.resolve(here, '..', '..')
const argv = process.argv.slice(2)
const arg = (name, def) => {
  const i = argv.indexOf('--' + name)
  return i >= 0 && argv[i + 1] && !argv[i + 1].startsWith('--') ? argv[i + 1] : def
}
const has = (name) => argv.includes('--' + name)
const refsDir = path.resolve(arg('refs', path.join(repo, 'references')))
const cacheDir = path.resolve(arg('cache', path.join(here, '.cache')))
const outDir = path.resolve(arg('out', path.join(repo, 'server', 'internal', 'httpapi', 'presets')))
const date = arg('date', new Date().toISOString().slice(0, 10))

const URLS = {
  'litellm.json': 'https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json',
  'modelsdev.json': 'https://models.dev/api.json',
  'openrouter.json': 'https://openrouter.ai/api/v1/models',
}

// ---------- 工具 ----------
const normKey = (id) =>
  String(id)
    .toLowerCase()
    .trim()
    .replace(/^.*\//, '')
    .replace(/:.*$/, '')
    .replace(/[._\s]/g, '-')
const toNum = (v) => {
  const n = Number(String(v ?? '').replace(/_/g, ''))
  return Number.isFinite(n) && n > 0 ? Math.round(n) : 0
}
const uniq = (a) => [...new Set(a)]

// ---------- 事实来源 ----------
// 每个来源是 Map<normKey, rec>；rec = {ctx,out,vision,tools,reasoning,web,mods,kind,controls,name}
const sources = [] // {name, label, map}

function addSource(name, label, map) {
  sources.push({ name, label, map })
  console.log(`来源 ${name}: ${map.size} 条`)
}

function kindFromCaps(caps) {
  const c = new Set(caps)
  if (c.has('embedding')) return 'embedding'
  if (c.has('rerank')) return 'rerank'
  if (c.has('video-generation') && !c.has('function-call')) return 'video_gen'
  if (c.has('image-generation')) return 'image_gen'
  if (c.has('audio-generation') && !c.has('audio-recognition') && !c.has('function-call')) return 'tts'
  if (c.has('audio-recognition') && !c.has('function-call') && c.size <= 2) return 'transcription'
  return 'chat'
}

function loadCherry() {
  const f = path.join(refsDir, 'cherry-studio', 'packages', 'provider-registry', 'data', 'models.json')
  if (!fs.existsSync(f)) return
  const j = JSON.parse(fs.readFileSync(f, 'utf8'))
  const map = new Map()
  for (const m of j.models) {
    const caps = m.capabilities || []
    const mods = (m.inputModalities || []).map((x) => x)
    map.set(normKey(m.id), {
      id: m.id,
      name: m.name,
      owner: m.ownedBy,
      ctx: toNum(m.contextWindow),
      out: toNum(m.maxOutputTokens),
      vision: caps.includes('image-recognition'),
      tools: caps.includes('function-call'),
      reasoning: caps.includes('reasoning'),
      web: caps.includes('web-search'),
      mods,
      kind: kindFromCaps(caps),
      controls: m.reasoning || null,
    })
  }
  addSource('cherry', 'cherry-studio facts', map)
}

function loadModelsDev() {
  const f = path.join(cacheDir, 'modelsdev.json')
  if (!fs.existsSync(f)) return
  const j = JSON.parse(fs.readFileSync(f, 'utf8'))
  const rank = ['openai', 'anthropic', 'google', 'deepseek', 'alibaba', 'zhipuai', 'moonshotai', 'xai', 'mistral', 'meta', 'minimax', 'bytedance', 'baidu', 'tencent']
  const provs = Object.keys(j).sort((a, b) => {
    const ra = rank.indexOf(a) < 0 ? 99 : rank.indexOf(a)
    const rb = rank.indexOf(b) < 0 ? 99 : rank.indexOf(b)
    return ra - rb
  })
  const map = new Map()
  for (const p of provs) {
    for (const [id, m] of Object.entries(j[p].models || {})) {
      const k = normKey(id)
      if (map.has(k)) continue
      const inp = m.modalities?.input || []
      const outm = m.modalities?.output || []
      let kind = 'chat'
      if (outm.includes('image') && !outm.includes('text')) kind = 'image_gen'
      else if (outm.includes('audio') && !outm.includes('text')) kind = 'tts'
      else if (outm.includes('video')) kind = 'video_gen'
      map.set(k, {
        ctx: toNum(m.limit?.context),
        out: toNum(m.limit?.output),
        vision: inp.includes('image'),
        tools: !!m.tool_call,
        reasoning: !!m.reasoning,
        mods: inp,
        kind,
      })
    }
  }
  addSource('models.dev', 'models.dev', map)
}

function loadLiteLLM() {
  const f = path.join(cacheDir, 'litellm.json')
  if (!fs.existsSync(f)) return
  const j = JSON.parse(fs.readFileSync(f, 'utf8'))
  const map = new Map()
  for (const [id, m] of Object.entries(j)) {
    if (id === 'sample_spec' || /^(anthropic|meta|amazon|mistral|cohere|ai21|deepseek|qwen|us|eu|apac)\./.test(id)) continue
    const k = normKey(id)
    // 不带厂商前缀的条目优先，带前缀的只在没有同名项时补充
    if (map.has(k) && !(map.get(k).prefixed && !id.includes('/'))) continue
    const modeMap = { chat: 'chat', completion: 'chat', responses: 'chat', embedding: 'embedding', rerank: 'rerank', image_generation: 'image_gen', video_generation: 'video_gen', audio_transcription: 'transcription', audio_speech: 'tts', moderation: 'moderation' }
    map.set(k, {
      prefixed: id.includes('/'),
      ctx: toNum(m.max_input_tokens ?? m.max_tokens),
      out: toNum(m.max_output_tokens),
      vision: !!m.supports_vision,
      tools: !!m.supports_function_calling,
      reasoning: !!m.supports_reasoning,
      web: !!m.supports_web_search,
      mods: m.supports_vision ? ['text', 'image'] : ['text'],
      kind: modeMap[m.mode] || 'chat',
    })
  }
  addSource('litellm', 'litellm', map)
}

function loadOpenRouter() {
  const f = path.join(cacheDir, 'openrouter.json')
  if (!fs.existsSync(f)) return
  const j = JSON.parse(fs.readFileSync(f, 'utf8'))
  const map = new Map()
  for (const m of j.data || []) {
    const k = normKey(m.id)
    if (map.has(k)) continue
    const inp = m.architecture?.input_modalities || []
    const sp = m.supported_parameters || []
    map.set(k, {
      ctx: toNum(m.context_length),
      out: toNum(m.top_provider?.max_completion_tokens),
      vision: inp.includes('image'),
      tools: sp.includes('tools'),
      reasoning: sp.includes('reasoning') || sp.includes('include_reasoning'),
      mods: inp,
      kind: (m.architecture?.output_modalities || []).includes('text') ? 'chat' : 'image_gen',
    })
  }
  addSource('openrouter', 'openrouter', map)
}

function loadLobe() {
  const dir = path.join(refsDir, 'lobe-chat', 'packages', 'model-bank', 'src', 'aiModels')
  if (!fs.existsSync(dir)) return
  const map = new Map()
  for (const f of fs.readdirSync(dir)) {
    if (!f.endsWith('.ts')) continue
    const text = fs.readFileSync(path.join(dir, f), 'utf8')
    // 顶层数组元素缩进两格：以 "  {" 开始，以 "  }," 结束
    const re = /^ {2}\{\r?\n([\s\S]*?)^ {2}\},?\r?$/gm
    let m
    while ((m = re.exec(text))) {
      const body = m[1]
      const id = /^ {4}id: '([^']+)'/m.exec(body)?.[1]
      if (!id) continue
      const ctx = toNum(/contextWindowTokens: ([\d_]+)/.exec(body)?.[1])
      const out = toNum(/maxOutput: ([\d_]+)/.exec(body)?.[1])
      const type = /^ {4}type: '([a-z]+)'/m.exec(body)?.[1] || 'chat'
      const k = normKey(id)
      if (map.has(k)) continue
      const kindMap = { chat: 'chat', embedding: 'embedding', image: 'image_gen', video: 'video_gen', tts: 'tts', stt: 'transcription', realtime: 'realtime', text2music: 'tts' }
      map.set(k, {
        ctx,
        out,
        vision: /vision: true/.test(body),
        tools: /functionCall: true/.test(body),
        reasoning: /reasoning: true/.test(body),
        web: /search: true/.test(body),
        mods: /vision: true/.test(body) ? ['text', 'image'] : ['text'],
        kind: kindMap[type] || 'chat',
      })
    }
  }
  addSource('lobe', 'lobe-chat facts', map)
}

async function ensureCache() {
  if (!has('fetch')) return
  fs.mkdirSync(cacheDir, { recursive: true })
  for (const [name, u] of Object.entries(URLS)) {
    const f = path.join(cacheDir, name)
    if (fs.existsSync(f) && !has('refetch')) continue
    try {
      const r = await fetch(u, { signal: AbortSignal.timeout(60000) })
      if (!r.ok) throw new Error('HTTP ' + r.status)
      fs.writeFileSync(f, Buffer.from(await r.arrayBuffer()))
      console.log('已下载', name)
    } catch (e) {
      console.warn('下载失败', name, e.message)
    }
  }
}

// 按优先级合并同一模型在各来源里的记录。ref 可以是多个候选名，取第一个有命中的。
function lookup(refs) {
  const order = ['cherry', 'models.dev', 'litellm', 'openrouter', 'lobe']
  const found = []
  for (const ref of [].concat(refs || [])) {
    const key = normKey(ref)
    for (const name of order) {
      const s = sources.find((x) => x.name === name)
      if (!s) continue
      let rec = s.map.get(key) || s.map.get(key + '-latest')
      if (!rec) {
        // 带日期 / preview 后缀的最短同名项
        let best = ''
        for (const k of s.map.keys()) {
          if (k.startsWith(key + '-') && /^-(\d{4,8}|\d{2}-\d{2}|preview|latest|exp)$/.test(k.slice(key.length)) && (!best || k.length < best.length)) best = k
        }
        if (best) rec = s.map.get(best)
      }
      if (rec) found.push({ s, rec })
    }
    if (found.length) break
  }
  return found
}

function mergeFacts(refs) {
  const found = lookup(refs)
  const f = { used: [], ctx: 0, out: 0, vision: undefined, tools: undefined, reasoning: undefined, web: undefined, mods: null, kind: null, controls: null, name: '' }
  const use = (label) => {
    if (!f.used.includes(label)) f.used.push(label)
  }
  for (const { s, rec } of found) {
    if (!f.ctx && rec.ctx) {
      f.ctx = rec.ctx
      use(s.label)
    }
    if (!f.out && rec.out) {
      f.out = rec.out
      use(s.label)
    }
    for (const k of ['vision', 'tools', 'reasoning', 'web']) {
      if (f[k] === undefined) {
        f[k] = rec[k]
        use(s.label)
      }
    }
    if (!f.mods && rec.mods && rec.mods.length) f.mods = rec.mods
    if (!f.kind) f.kind = rec.kind
    if (!f.controls && rec.controls) {
      f.controls = rec.controls
      use(s.label)
    }
    if (!f.name && rec.name) f.name = rec.name
  }
  return f
}

// ---------- 思考档位 ----------
const LABELS = { none: '关闭', minimal: '极低', low: '低', medium: '中', high: '高', xhigh: '极高', max: '最大', on: '开启', off: '关闭' }
const ORDER = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
const effortCfg = (ids, def, param = 'reasoning_effort') => {
  const lv = ORDER.filter((x) => ids.includes(x))
  const d = def && lv.includes(def) ? def : lv.includes('medium') ? 'medium' : lv.includes('high') ? 'high' : lv.find((x) => x !== 'none') || lv[0]
  return { type: 'effort', default: d, param, levels: lv.map((id) => ({ id, label: LABELS[id], value: id })) }
}
const budgetCfg = (min = 1024, max = 64000) => {
  const clamp = (v) => Math.max(min, Math.min(max, v))
  return {
    type: 'budget',
    default: 'medium',
    param: 'thinking_budget',
    levels: [
      { id: 'low', label: '低', value: clamp(2048) },
      { id: 'medium', label: '中', value: clamp(8192) },
      { id: 'high', label: '高', value: clamp(24576) },
    ],
  }
}
const toggleCfg = (param) => ({
  type: 'toggle',
  default: 'on',
  param,
  levels: [
    { id: 'on', label: '开启', value: true },
    { id: 'off', label: '关闭', value: false },
  ],
})
const noneCfg = () => ({ type: 'none', levels: [] })

// 从事实里的“思考控制”推导档位。dialect 来自种子文件的 defaults。
function deriveReasoning(f, dialect) {
  if (!f.reasoning) return null
  const c = f.controls
  if (!c || !c.controls || !c.controls.length) return noneCfg()
  const eff = c.controls.find((x) => x.kind === 'effort')
  const bud = c.controls.find((x) => x.kind === 'budget')
  const tog = c.controls.find((x) => x.kind === 'toggle')
  if (c.wireDialect === 'budget' && bud && dialect.budget === 'anthropic') return budgetCfg(bud.min || 1024, bud.max || 64000)
  if (eff && eff.values && eff.values.filter((v) => ORDER.includes(v)).length >= 1) {
    const vals = eff.values.filter((v) => ORDER.includes(v))
    if (tog && !vals.includes('none') && dialect.effortWithToggleNone) vals.push('none')
    if (vals.length === 1) return noneCfg()
    return effortCfg(vals, eff.default)
  }
  if (bud && dialect.budget === 'anthropic') return budgetCfg(bud.min || 1024, bud.max || 64000)
  if (bud && dialect.budget === 'effort') {
    const ids = ['low', 'medium', 'high']
    if ((bud.min === 0 || tog) && dialect.budgetNone !== false) ids.unshift('none')
    return effortCfg(ids, 'medium')
  }
  if (bud || tog) return toggleCfg(dialect.toggleParam || 'enable_thinking')
  return noneCfg()
}

function resolveRs(rs, f, dialect, rule) {
  if (rs === undefined || rs === 'auto') return deriveReasoning(f, dialect)
  if (rs === 'none') return noneCfg()
  if (rs === 'toggle') return toggleCfg(dialect.toggleParam || 'enable_thinking')
  if (rs === 'budget') return budgetCfg()
  if (typeof rs === 'string') {
    const m = /^effort:([a-z,]+)(?::([a-z]+))?$/.exec(rs)
    if (m) return effortCfg(m[1].split(','), m[2])
    throw new Error(`规则 ${rule.id}: 未知的 rs "${rs}"`)
  }
  return rs
}

// ---------- 规则构建 ----------
const CAP_LETTERS = { v: 'vision', t: 'tools', r: 'reasoning', w: 'web_search' }
const MOD_LETTERS = { t: 'text', i: 'image', a: 'audio', v: 'video', p: 'pdf' }
const NON_CHAT = new Set(['embedding', 'rerank', 'image_gen', 'video_gen', 'tts', 'transcription', 'realtime', 'moderation'])
const modName = (m) => ({ text: 'text', image: 'image', audio: 'audio', video: 'video', pdf: 'pdf', file: 'file' })[m]

function buildRule(spec, vendorCfg, extra = {}) {
  const dialect = vendorCfg.defaults || {}
  const f = mergeFacts(spec.ref || spec.id)
  const rule = {
    id: spec.id,
    family: spec.family,
    vendor: vendorCfg.vendor,
    priority: spec.prio ?? (spec.fb ? 50 : 100),
    patterns: spec.re,
  }
  let kind = spec.kind || (f.kind && NON_CHAT.has(f.kind) ? f.kind : 'chat')
  rule.kind = kind
  const used = []
  if (kind !== 'chat') {
    const capName = kind
    rule.capabilities = [capName]
  } else {
    let caps
    if (spec.caps !== undefined) {
      caps = [...spec.caps].map((c) => CAP_LETTERS[c])
      used.push('curated')
    } else {
      caps = []
      if (f.vision) caps.push('vision')
      if (f.tools) caps.push('tools')
      if (f.reasoning) caps.push('reasoning')
      if (f.web) caps.push('web_search')
      used.push(...f.used)
    }
    // 有思考配置的必然具备 reasoning 能力
    rule.capabilities = caps
  }
  const ctx = spec.ctx ?? f.ctx
  const out = spec.out ?? f.out
  rule.contextWindow = ctx || 0
  rule.maxOutput = out || 0
  if (kind !== 'chat') {
    // 非聊天模型的“最大输出”在来源里常是向量维度等无关数字；只有嵌入模型保留输入长度
    rule.maxOutput = 0
    if (kind !== 'embedding' && kind !== 'rerank') rule.contextWindow = 0
  }
  if (spec.ctx !== undefined || spec.out !== undefined) used.push('curated')
  if (ctx === f.ctx || out === f.out) used.push(...f.used)

  let mods
  if (spec.mods !== undefined) mods = [...spec.mods].map((c) => MOD_LETTERS[c])
  else if (f.mods) mods = uniq(f.mods.map(modName).filter(Boolean))
  else mods = rule.capabilities.includes('vision') ? ['text', 'image'] : ['text']
  if (kind === 'tts' && spec.mods === undefined) mods = ['text']
  if (kind === 'transcription' && spec.mods === undefined) mods = ['audio']
  if (!mods.length) mods = ['text']
  if (kind === 'chat' && !mods.includes('text')) mods.unshift('text')
  rule.inputModalities = mods

  if (kind === 'chat') {
    const rs = resolveRs(spec.rs ?? (rule.capabilities.includes('reasoning') ? 'auto' : null), f, dialect, spec)
    if (spec.rs !== undefined) used.push('curated')
    if (rs) {
      rule.reasoning = rs
      if (!rule.capabilities.includes('reasoning')) rule.capabilities.push('reasoning')
    } else rule.reasoning = null
    rule.thinkingVisibility = rs ? spec.vis || dialect.vis || 'none' : 'none'
  } else {
    rule.reasoning = null
    rule.thinkingVisibility = 'none'
  }
  rule.supportsStreaming = spec.stream !== false && kind !== 'embedding' && kind !== 'rerank'
  if (spec.temp) [rule.temperatureMin, rule.temperatureMax] = spec.temp
  else if (dialect.temp) [rule.temperatureMin, rule.temperatureMax] = dialect.temp
  if (spec.topp) [rule.topPMin, rule.topPMax] = spec.topp
  if (spec.notes) rule.notes = spec.notes
  rule.defaultEnabled = !(kind !== 'chat' && kind !== 'tts' && kind !== 'transcription')
  rule.source = uniq([...used, ...(spec.src || []), ...(extra.src || [])])
  if (!rule.source.length) rule.source = ['curated']
  rule.updatedAt = date
  return rule
}

// 对一个厂商文件里的所有规则应用 adjust（按规则 id 匹配）。
function applyAdjust(rule, vendorCfg) {
  for (const a of vendorCfg.adjust || []) {
    if (!new RegExp(a.re, 'i').test(rule.id)) continue
    if (a.not && new RegExp(a.not, 'i').test(rule.id)) continue
    const s = a.set || {}
    if (s.ctx !== undefined) rule.contextWindow = s.ctx
    if (s.out !== undefined) rule.maxOutput = s.out
    if (s.vis !== undefined && rule.reasoning) rule.thinkingVisibility = s.vis
    if (s.temp) [rule.temperatureMin, rule.temperatureMax] = s.temp
    if (s.topp) [rule.topPMin, rule.topPMax] = s.topp
    if (s.notes) rule.notes = s.notes
    if (s.rs && rule.kind === 'chat') {
      rule.reasoning = resolveRs(s.rs, {}, vendorCfg.defaults || {}, rule)
      if (!rule.capabilities.includes('reasoning')) rule.capabilities.push('reasoning')
      if (!rule.thinkingVisibility || rule.thinkingVisibility === 'none') rule.thinkingVisibility = s.vis || (vendorCfg.defaults || {}).vis || 'none'
    }
    if (s.dropCaps) rule.capabilities = rule.capabilities.filter((c) => !s.dropCaps.includes(c))
    if (s.addCaps) for (const c of s.addCaps) if (!rule.capabilities.includes(c)) rule.capabilities.push(c)
    if (!rule.source.includes('curated')) rule.source.push('curated')
  }
}

// 由 cherry 的模型 id 生成匹配正则：版本号里的 - 允许写成 . 或 -。
function idToPattern(id) {
  const t = id.split('-')
  let s = '^'
  t.forEach((tok, i) => {
    if (i > 0) s += i > 0 && /\d$/.test(t[i - 1]) && /^\d{1,2}[a-z]?$/.test(tok) ? '[.-]' : '-'
    s += tok.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  })
  return s + '(?:[-_@].*)?$'
}

// ---------- 主流程 ----------
async function main() {
  await ensureCache()
  loadCherry()
  loadModelsDev()
  loadLiteLLM()
  loadOpenRouter()
  loadLobe()
  const cherry = sources.find((s) => s.name === 'cherry')
  // 仓库里的预设是带 references/ 生成的快照；缺了它重新生成会丢掉数百条规则
  if (!cherry && !has('partial')) {
    console.error('缺少 references/cherry-studio，直接生成会删掉大量现有规则。确实要只用公开来源重建时加 --partial。')
    process.exit(1)
  }

  const seedDir = path.join(here, 'seed')
  const cfgs = fs
    .readdirSync(seedDir)
    .filter((f) => f.endsWith('.json'))
    .sort()
    .map((f) => ({ file: f, ...JSON.parse(fs.readFileSync(path.join(seedDir, f), 'utf8')) }))

  fs.mkdirSync(outDir, { recursive: true })
  for (const f of fs.readdirSync(outDir)) if (f.endsWith('.json')) fs.unlinkSync(path.join(outDir, f))

  // 先收集所有种子规则，用于判断“缺口”
  const curatedAll = []
  for (const cfg of cfgs) for (const r of cfg.rules) curatedAll.push({ r, cfg })
  const nonFallback = curatedAll.filter((x) => !x.r.fb && (x.r.prio ?? 100) < 300).map((x) => x.r.re.map((p) => new RegExp(p, 'i')))

  // 通用的非聊天规则（优先级 >= 300）：用于给缺口规则指定类型
  const generic = curatedAll
    .filter((x) => (x.r.prio ?? 100) >= 300 && x.r.kind)
    .map((x) => ({ kind: x.r.kind, res: x.r.re.map((p) => new RegExp(p, 'i')) }))

  const ids = new Set()
  const stats = {}
  let total = 0
  for (const cfg of cfgs) {
    const rules = []
    for (const spec of cfg.rules) {
      if (!spec.id || !spec.family || !Array.isArray(spec.re)) throw new Error(`${cfg.file}: 规则缺少 id / family / re: ${JSON.stringify(spec).slice(0, 80)}`)
      const rule = buildRule(spec, cfg)
      if (rule.kind === 'chat' && !rule.contextWindow) console.warn(`警告 ${cfg.file} ${rule.id}: 没有取到上下文长度`)
      rules.push(rule)
    }
    // 缺口：cherry 里归属本文件、且没有被任何非兜底种子规则覆盖的模型
    const gaps = []
    if (cherry && cfg.cherryOwners) {
      for (const [key, rec] of cherry.map) {
        if (!cfg.cherryOwners.includes(rec.owner)) continue
        if ((cfg.skipIds || []).includes(key)) continue
        if (key.length < 4) continue
        if (nonFallback.some((rs) => rs.some((re) => re.test(key)))) continue
        gaps.push({ key, rec })
      }
      gaps.sort((a, b) => b.key.length - a.key.length || (a.key < b.key ? -1 : 1))
      for (const { key, rec } of gaps) {
        const spec = { id: key, family: rec.name || key, re: [idToPattern(key)], ref: key }
        const gk = generic.find((g) => g.res.some((re) => re.test(key)))
        if (gk) spec.kind = gk.kind
        const rule = buildRule(spec, cfg, { src: [] })
        rule.priority = rule.kind === 'chat' ? 80 : 310
        rule.source = uniq(rule.source.filter((s) => s !== 'curated'))
        rules.push(rule)
      }
    }
    for (const rule of rules) applyAdjust(rule, cfg)
    for (const rule of rules) {
      let id = rule.id
      for (let n = 2; ids.has(id); n++) id = `${rule.id}~${n}`
      rule.id = id
      ids.add(id)
      for (const k of Object.keys(rule)) if (rule[k] === undefined) delete rule[k]
    }
    const base = cfg.file.replace(/\.json$/, '')
    fs.writeFileSync(path.join(outDir, base + '.json'), '{"vendor":' + JSON.stringify(cfg.vendor) + ',"label":' + JSON.stringify(cfg.label || cfg.vendor) + ',"rules":[\n' + rules.map((r) => JSON.stringify(r)).join(',\n') + '\n]}\n')
    stats[base] = { curated: cfg.rules.length, gap: gaps.length }
    total += rules.length
  }
  const meta = {
    version: 1,
    generatedAt: date,
    description: '模型预设库：按模型名匹配上下文、最大输出、能力、思考档位等建议值。由 scripts/gen-presets/gen.mjs 生成。',
    sources: [
      { name: 'curated', note: '我们自己整理的规则、正则与思考档位写法', license: '本项目' },
      { name: 'cherry-studio facts', note: '仅取事实性数据：模型名、上下文长度、最大输出、能力、思考控制方式；未拷贝其代码与文件结构', license: 'AGPL-3.0（仅事实数据，不拷贝代码）' },
      { name: 'lobe-chat facts', note: '仅取事实性数据：上下文长度、最大输出、能力', license: 'LobeHub Community License（仅事实数据，不拷贝代码）' },
      { name: 'models.dev', note: '上下文长度、最大输出、能力、模态', license: 'MIT' },
      { name: 'litellm', note: '上下文长度、最大输出、能力、模式', license: 'MIT' },
      { name: 'openrouter', note: '上下文长度、最大输出、输入模态、支持的参数', license: '公开 API' },
    ],
  }
  fs.writeFileSync(path.join(outDir, '_meta.json'), JSON.stringify(meta, null, 1) + '\n')
  console.log('规则总数', total)
  console.log(stats)
}

main().catch((e) => {
  console.error(e)
  process.exit(1)
})
