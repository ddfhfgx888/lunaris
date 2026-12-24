#!/usr/bin/env node
// 用生成好的预设库试匹配模型名（与服务端同样的规则：去厂商前缀与 :tag，大小写不敏感，优先级高的先匹配）。
//   node scripts/gen-presets/check.mjs gpt-4o-2024-08-06 claude-3-7-sonnet-20250219
//   node scripts/gen-presets/check.mjs --file names.txt
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const dir = path.resolve(here, '..', '..', 'server', 'internal', 'httpapi', 'presets')
const rules = []
let order = 0
for (const f of fs.readdirSync(dir).sort()) {
  if (!f.endsWith('.json') || f.startsWith('_')) continue
  for (const r of JSON.parse(fs.readFileSync(path.join(dir, f), 'utf8')).rules) {
    rules.push({ ...r, order: order++, res: r.patterns.map((p) => new RegExp(p, 'i')) })
  }
}
rules.sort((a, b) => b.priority - a.priority || a.order - b.order)

const norm = (n) =>
  n
    .toLowerCase()
    .trim()
    .replace(/^.*\//, '')
    .replace(/:.*$/, '')
    .replace(/^(us|eu|apac|global)\./, '')
    .replace(/^(anthropic|meta|amazon|mistral|cohere|ai21|deepseek|qwen)\./, '')

const argv = process.argv.slice(2)
let names = argv
if (argv[0] === '--file') names = fs.readFileSync(argv[1], 'utf8').split(/\r?\n/).filter(Boolean)
let miss = 0
for (const name of names) {
  const n = norm(name)
  const r = rules.find((x) => x.res.some((re) => re.test(n)))
  if (!r) {
    miss++
    console.log(`${name.padEnd(48)} -> (无)`)
    continue
  }
  const rs = r.reasoning ? `${r.reasoning.type}${r.reasoning.levels.length ? '[' + r.reasoning.levels.map((l) => l.id).join(',') + ']' : ''}` : '-'
  console.log(`${name.padEnd(48)} -> ${r.id.padEnd(30)} ${r.kind.padEnd(10)} ctx=${r.contextWindow} out=${r.maxOutput} caps=${r.capabilities.join('+')} rs=${rs} vis=${r.thinkingVisibility}`)
}
if (names.length > 1) console.log(`未匹配 ${miss}/${names.length}`)
