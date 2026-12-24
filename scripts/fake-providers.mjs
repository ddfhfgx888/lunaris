#!/usr/bin/env node
// 测试用“假厂商”：模拟各家的原生协议（流式），不连任何真实厂商；会校验鉴权头 / 签名与请求格式，文档写明会 400 的参数也返回 400。
//   node scripts/fake-providers.mjs [端口，默认 9200]        需要后端设置 LUNARIS_ALLOW_PRIVATE_NET=1 才能访问本机地址
// 后台添加渠道时的 Base URL（H = http://127.0.0.1:9200）：
//   OpenAI 兼容 / Responses  H/v1          OpenRouter  H/api/v1         Anthropic  H/v1         Gemini  H/v1beta
//   Azure                    H             Bedrock     H（编辑渠道里填）  Vertex     H/v1（编辑渠道里填）
// 密钥：除下面两种外随便填；含 bad 的密钥一律返回该厂商的认证错误。
//   Bedrock 访问密钥：{"accessKeyId":"AKIAFAKEFAKEFAKE","secretAccessKey":"fake-secret-access-key"}（校验 SigV4）；其它字符串当 Bedrock API Key。
//   Vertex 服务账号：GET H/_fake/service-account.json 取一份（密钥对每次启动重新生成）；后端默认去 Google 官方地址换令牌，
//   要连到这里需用 go build -ldflags "-X github.com/lunaris-ai/lunaris/server/internal/gateway.googleTokenURL=H/token" 构建。
// 用户消息里的关键字：search → 调用 web_search 工具；midfail → 输出一半后报错；fail400 / fail429 / fail500 → 直接报错；long → 长回复；其余回显。
// GET H/_fake/log 看最近的请求（不含密钥）；POST H/search 是假的 Tavily。更简单的 OpenAI 兼容上游见 fake-upstream.mjs。
import http from 'node:http';
import crypto from 'node:crypto';
import zlib from 'node:zlib';

const port = Number(process.argv[2] || process.env.PORT || 9200);
const delay = Number(process.env.TOKEN_DELAY_MS || 40);
const sleep = ms => new Promise(r => setTimeout(r, ms));
const AWS = { id: 'AKIAFAKEFAKEFAKE', secret: 'fake-secret-access-key' };
const { publicKey, privateKey } = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 });
const saToken = 'ya29.fake-' + crypto.randomBytes(8).toString('hex');
const serviceAccount = { type: 'service_account', project_id: 'fake-project', private_key_id: 'fake', private_key: privateKey.export({ type: 'pkcs8', format: 'pem' }), client_email: 'fake@fake-project.iam.gserviceaccount.com', token_uri: 'https://oauth2.googleapis.com/token' };
const log = [];

class Fail extends Error { constructor(status, message, type) { super(message); Object.assign(this, { status, type }); } }
const need = (ok, msg) => { if (!ok) throw new Fail(400, msg); };
const auth = (ok, msg = 'invalid api key') => { if (!ok) throw new Fail(401, msg); };
const good = k => !!k && !/bad/i.test(k);
const bearer = req => /^Bearer (\S+)$/.exec(req.headers.authorization ?? '')?.[1];

const para = '这是来自假厂商的回复，用来测试流式显示、自动滚动与“回到底部”按钮。';
const chunks = t => t.match(/[\s\S]{1,6}/g) ?? [];
const textOf = c => (typeof c === 'string' ? c : (c ?? []).map(p => p.text ?? '').join(' '));

/** 按用户最后一句话决定这次怎么回答。q：最后一句话；n：消息条数；tools：工具名；done：本轮已经有工具结果 */
function plan({ q, n, tools = [], done = false }) {
  const f = /fail(400|429|500)/.exec(q);
  if (f) throw new Fail(Number(f[1]), `fake failure ${f[1]}`);
  if (/search/i.test(q) && !done && tools.includes('web_search')) return { tool: { name: 'web_search', args: { query: 'cats' } }, text: '' };
  if (/标题|title/i.test(q) && q.length < 4000) return { text: '测试对话' };
  const tail = `（你说：${q.slice(0, 60)}；共 ${n} 条消息${done ? '；已收到工具结果 [1]' : ''}）`;
  if (/midfail/.test(q)) return { text: '这段话说到一半就会', fail: true };
  return { text: /long/.test(q) ? Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 段：${para}`).join('\n\n') + '\n\n' + tail : para + tail };
}
const usageOf = (b, p) => ({ in: Math.ceil(JSON.stringify(b).length / 4), out: Math.ceil((p.text.length + JSON.stringify(p.tool ?? '').length) / 2), cached: 4 });
const THOUGHT = '先理解问题，再组织回答。';

// ---------- OpenAI chat/completions（兼容、OpenRouter、Azure）与 Responses ----------

const reasoningModel = m => /(^|[^a-z0-9])(o[1-9]|gpt-[56])/.test(m);

function checkOpenAI(b, model, strict) {
  need(Array.isArray(b.messages) && b.messages.length, "Missing required parameter: 'messages'.");
  if (strict && reasoningModel(model)) {
    need(b.max_tokens === undefined, "Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.");
    need(b.temperature === undefined && b.top_p === undefined, "Unsupported parameter: 'temperature' is not supported with this model.");
  }
  const calls = new Set(b.messages.flatMap(m => (m.tool_calls ?? []).map(c => c.id)));
  for (const m of b.messages) if (m.role === 'tool') need(calls.has(m.tool_call_id), "messages with role 'tool' must be a response to a preceding message with 'tool_calls'.");
  for (const id of calls) need(id.length <= 40, 'Invalid tool_calls id: string too long.');
}

async function openaiChat(res, b, model, strict, openrouter) {
  checkOpenAI(b, model, strict);
  if (/gpt-6(\.[1-9])?-astra/.test(model) && strict) need(!b.tools?.length, 'Function tools with this model are only supported in /v1/responses.');
  const last = b.messages.map(m => m.role).lastIndexOf('user');
  const p = plan({ q: textOf(b.messages[last]?.content), n: b.messages.length, tools: (b.tools ?? []).map(t => t.function.name), done: b.messages.slice(last).some(m => m.role === 'tool') });
  const u = usageOf(b, p);
  if (openrouter && b.messages.slice(last).some(m => m.tool_calls)) need(b.messages.slice(last).some(m => m.reasoning_details?.[0]?.signature === 'or-sig'), 'reasoning_details must be passed back unmodified');
  const usage = { prompt_tokens: u.in, completion_tokens: u.out, total_tokens: u.in + u.out, prompt_tokens_details: { cached_tokens: u.cached }, ...(openrouter ? { cost: 0.00123 } : {}) };
  const call = p.tool && [{ index: 0, id: 'call_fake1', type: 'function', function: { name: p.tool.name, arguments: JSON.stringify(p.tool.args) } }];
  if (!b.stream) return json(res, { id: 'chatcmpl-fake', choices: [{ message: { role: 'assistant', content: p.text, ...(call ? { tool_calls: call } : {}) }, finish_reason: call ? 'tool_calls' : 'stop' }], usage });
  sse(res);
  const send = d => res.write(`data: ${JSON.stringify({ id: openrouter ? 'gen-fake' : 'chatcmpl-fake', object: 'chat.completion.chunk', model, ...d })}\n\n`);
  if (openrouter) send({ choices: [{ index: 0, delta: { reasoning: THOUGHT, reasoning_details: [{ type: 'reasoning.text', index: 0, text: THOUGHT, signature: 'or-sig' }] } }] });
  else if (/reason|o3|deepseek/.test(model)) send({ choices: [{ index: 0, delta: { reasoning_content: THOUGHT } }] });
  for (const c of chunks(p.text)) { send({ choices: [{ index: 0, delta: { content: c } }] }); await sleep(delay); }
  if (p.fail) { send({ error: { code: 502, message: 'Provider disconnected' }, choices: [{ index: 0, delta: { content: '' }, finish_reason: 'error' }] }); return res.end(); }
  send({ choices: [{ index: 0, delta: call ? { tool_calls: call } : {}, finish_reason: call ? 'tool_calls' : 'stop' }] });
  send({ choices: [], usage });
  res.end('data: [DONE]\n\n');
}

async function openaiResponses(res, b) {
  need(b.messages === undefined && b.max_tokens === undefined && b.reasoning_effort === undefined, "Unsupported parameter: 'messages'. In the Responses API, use 'input'.");
  need(Array.isArray(b.input) && b.input.length, "Missing required parameter: 'input'.");
  if (reasoningModel(b.model)) need(b.temperature === undefined && b.top_p === undefined, "Unsupported parameter: 'temperature' is not supported with this model.");
  for (const t of b.tools ?? []) need(t.type === 'function' && t.name, "Missing required parameter: 'tools[0].name'.");
  const calls = new Set(b.input.filter(i => i.type === 'function_call').map(i => i.call_id));
  for (const i of b.input) if (i.type === 'function_call_output') need(calls.has(i.call_id), `No tool call found for function call output with call_id ${i.call_id}.`);
  const last = b.input.map(i => i.role).lastIndexOf('user');
  const turn = b.input.slice(last);
  if (reasoningModel(b.model) && turn.some(i => i.type === 'function_call')) need(turn.some(i => i.type === 'reasoning' && i.encrypted_content === 'enc-fake'), "Item 'fc_fake' of type 'function_call' was provided without its required 'reasoning' item.");
  const p = plan({ q: textOf(b.input[last]?.content), n: b.input.length, tools: (b.tools ?? []).map(t => t.name), done: turn.some(i => i.type === 'function_call_output') });
  const u = usageOf(b, p);
  const think = reasoningModel(b.model);
  const usage = { input_tokens: u.in, input_tokens_details: { cached_tokens: u.cached }, output_tokens: u.out + (think ? 12 : 0), output_tokens_details: { reasoning_tokens: think ? 12 : 0 }, total_tokens: u.in + u.out };
  const out = [];
  if (think) out.push({ type: 'reasoning', id: 'rs_fake', summary: [{ type: 'summary_text', text: THOUGHT }], encrypted_content: 'enc-fake' });
  out.push(p.tool ? { type: 'function_call', id: 'fc_fake', call_id: 'call_fake1', name: p.tool.name, arguments: JSON.stringify(p.tool.args), status: 'completed' }
    : { type: 'message', id: 'msg_fake', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text: p.text, annotations: [] }] });
  if (!b.stream) return json(res, { id: 'resp_fake', object: 'response', status: 'completed', output: out, usage });
  sse(res);
  let seq = 0;
  const ev = (type, d) => res.write(`event: ${type}\ndata: ${JSON.stringify({ type, sequence_number: seq++, ...d })}\n\n`);
  ev('response.created', { response: { id: 'resp_fake', status: 'in_progress' } });
  for (const [i, item] of out.entries()) {
    ev('response.output_item.added', { output_index: i, item: { ...item, status: 'in_progress' } });
    if (item.type === 'reasoning' && b.reasoning?.summary) ev('response.reasoning_summary_text.delta', { output_index: i, delta: THOUGHT });
    if (item.type === 'message') for (const c of chunks(p.text)) { ev('response.output_text.delta', { output_index: i, delta: c }); await sleep(delay); }
    if (p.fail && item.type === 'message') { ev('response.failed', { response: { id: 'resp_fake', status: 'failed', error: { code: 'server_error', message: 'The server had an error' } } }); return res.end(); }
    ev('response.output_item.done', { output_index: i, item });
  }
  ev('response.completed', { response: { id: 'resp_fake', status: 'completed', output: out, usage } });
  res.end();
}

// ---------- Anthropic Messages（直连与 Vertex rawPredict） ----------

/** 思考与采样参数的规则，Bedrock 的 additionalModelRequestFields 也用同一套 */
function checkClaude(model, thinking, sampling, maxTokens) {
  const fresh = /claude-\w+-(4-[7-9]|[5-9])/.test(model);
  if (fresh) {
    need(!sampling, '`temperature` and `top_p` are not supported for this model.');
    need(thinking?.type !== 'enabled', '"thinking.type.enabled" is not supported for this model. Use "thinking.type.adaptive" and "output_config.effort".');
  } else if (/claude-\w+-4-5/.test(model)) need(thinking?.type !== 'adaptive', 'adaptive thinking is not supported on this model');
  if (thinking?.type === 'enabled') need(thinking.budget_tokens >= 1024 && thinking.budget_tokens < maxTokens, '`max_tokens` must be greater than `thinking.budget_tokens`.');
}

async function anthropic(res, b, model) {
  need(b.max_tokens > 0, 'max_tokens: Field required');
  need(b.messages?.length && b.messages[0].role === 'user', 'messages: first message must use the "user" role');
  checkClaude(model, b.thinking, b.temperature !== undefined || b.top_p !== undefined, b.max_tokens);
  b.messages.forEach((m, i) => {
    need(['user', 'assistant'].includes(m.role), 'messages: Unexpected role');
    for (const c of Array.isArray(m.content) ? m.content : []) {
      if (c.type === 'text') need(c.text, 'messages: text content blocks must be non-empty');
      if (c.type === 'tool_use') need(/^[a-zA-Z0-9_-]{1,64}$/.test(c.id), 'tool_use.id: String should match pattern');
      if (c.type === 'tool_result') need((b.messages[i - 1]?.content ?? []).some?.(x => x.type === 'tool_use' && x.id === c.tool_use_id), 'unexpected `tool_use_id` found in `tool_result` blocks');
      if (c.type === 'thinking') need(c.signature === 'sig-fake', 'Invalid `signature` in `thinking` block');
    }
  });
  for (const t of b.tools ?? []) need(t.name && t.input_schema?.type === 'object', 'tools.0.input_schema.type: Field required');
  const users = b.messages.filter(m => m.role === 'user');
  const lastC = users.at(-1).content;
  const done = Array.isArray(lastC) && lastC.some(c => c.type === 'tool_result');
  const ask = done ? users.filter(m => typeof m.content === 'string' || m.content.some(c => c.type === 'text')).at(-1) : users.at(-1);
  if (done && b.thinking && b.thinking.type !== 'disabled') need(b.messages.at(-2).content[0]?.type === 'thinking', 'Expected `thinking` or `redacted_thinking`, but found `tool_use`.');
  const p = plan({ q: textOf(ask?.content), n: b.messages.length, tools: (b.tools ?? []).map(t => t.name), done });
  const u = usageOf(b, p);
  const usage = { input_tokens: u.in - u.cached, cache_read_input_tokens: u.cached, cache_creation_input_tokens: 0, output_tokens: 1 };
  const blocks = [];
  if (b.thinking && b.thinking.type !== 'disabled') blocks.push({ type: 'thinking', thinking: THOUGHT, signature: 'sig-fake' });
  if (p.text) blocks.push({ type: 'text', text: p.text });
  if (p.tool) blocks.push({ type: 'tool_use', id: 'toolu_fake1', name: p.tool.name, input: p.tool.args });
  const stop = p.tool ? 'tool_use' : 'end_turn';
  if (!b.stream) return json(res, { id: 'msg_fake', type: 'message', role: 'assistant', model, content: blocks, stop_reason: stop, usage: { ...usage, output_tokens: u.out } });
  sse(res);
  const ev = (e, d) => res.write(`event: ${e}\ndata: ${JSON.stringify({ type: e, ...d })}\n\n`);
  ev('message_start', { message: { id: 'msg_fake', type: 'message', role: 'assistant', model, content: [], usage } });
  for (const [index, c] of blocks.entries()) {
    const delta = d => ev('content_block_delta', { index, delta: d });
    if (c.type === 'thinking') { ev('content_block_start', { index, content_block: { type: 'thinking', thinking: '', signature: '' } }); delta({ type: 'thinking_delta', thinking: c.thinking }); delta({ type: 'signature_delta', signature: c.signature }); }
    if (c.type === 'text') { ev('content_block_start', { index, content_block: { type: 'text', text: '' } }); for (const t of chunks(c.text)) { delta({ type: 'text_delta', text: t }); await sleep(delay); } }
    if (c.type === 'tool_use') { ev('content_block_start', { index, content_block: { type: 'tool_use', id: c.id, name: c.name, input: {} } }); for (const t of chunks(JSON.stringify(c.input))) delta({ type: 'input_json_delta', partial_json: t }); }
    if (p.fail && c.type === 'text') { ev('error', { error: { type: 'overloaded_error', message: 'Overloaded' } }); return res.end(); }
    ev('content_block_stop', { index });
  }
  ev('message_delta', { delta: { stop_reason: stop }, usage: { output_tokens: u.out } });
  ev('message_stop', {});
  res.end();
}

// ---------- Gemini generateContent（直连与 Vertex） ----------

async function gemini(res, b, model, stream) {
  need(b.contents?.length, 'contents is not specified');
  need(b.contents[0].role === 'user' && b.contents.at(-1).role === 'user', 'Please ensure that the request starts and ends with a user turn.');
  const tc = b.generationConfig?.thinkingConfig;
  need(!(tc?.thinkingBudget !== undefined && tc?.thinkingLevel), 'You can only set only one of thinking budget and thinking level.');
  const v3 = /gemini-[3-9]/.test(model);
  if (tc?.thinkingLevel) need(v3, 'Thinking level is not supported for this model.');
  const lastAsk = b.contents.findLastIndex(c => c.role === 'user' && c.parts.some(p => p.text !== undefined));
  const turn = b.contents.slice(lastAsk);
  if (v3) for (const c of turn) { const f = c.parts.find(p => p.functionCall); if (f) need(f.thoughtSignature === 'c2lnLWZha2U=' || f.thoughtSignature === 'skip_thought_signature_validator', `Function call is missing a thought_signature in functionCall parts (${f.functionCall.name}).`); }
  const p = plan({ q: textOf(b.contents[lastAsk]?.parts), n: b.contents.length, tools: (b.tools ?? []).flatMap(t => (t.functionDeclarations ?? []).map(f => f.name)), done: turn.some(c => c.parts.some(x => x.functionResponse)) });
  const u = usageOf(b, p);
  const think = !!tc?.includeThoughts;
  const usageMetadata = { promptTokenCount: u.in, candidatesTokenCount: u.out, cachedContentTokenCount: u.cached, ...(think ? { thoughtsTokenCount: 12 } : {}), totalTokenCount: u.in + u.out + (think ? 12 : 0) };
  const call = p.tool && { functionCall: { id: 'fc1', name: p.tool.name, args: p.tool.args }, ...(v3 ? { thoughtSignature: 'c2lnLWZha2U=' } : {}) };
  const thought = think ? [{ text: THOUGHT, thought: true }] : [];
  if (!stream) return json(res, { candidates: [{ content: { role: 'model', parts: [...thought, ...(p.text ? [{ text: p.text }] : []), ...(call ? [call] : [])] }, finishReason: 'STOP' }], usageMetadata });
  sse(res);
  const send = d => res.write(`data: ${JSON.stringify(d)}\n\n`);
  const part = x => send({ candidates: [{ content: { role: 'model', parts: [x] } }], usageMetadata: { promptTokenCount: u.in } });
  thought.forEach(part);
  for (const c of chunks(p.text)) { part({ text: c }); await sleep(delay); }
  if (p.fail) { send({ error: { code: 503, message: 'The model is overloaded.', status: 'UNAVAILABLE' } }); return res.end(); }
  if (call) part(call);
  send({ candidates: [{ content: { role: 'model', parts: [{ text: '' }] }, finishReason: 'STOP' }], usageMetadata });
  res.end();
}

// ---------- Bedrock Converse ----------

/** AWS eventstream 二进制帧：总长、头长、prelude CRC、头、载荷、整帧 CRC */
function frame(headers, payload) {
  const h = Buffer.concat(Object.entries(headers).map(([k, v]) => { const len = Buffer.alloc(2); len.writeUInt16BE(Buffer.byteLength(v)); return Buffer.concat([Buffer.from([k.length]), Buffer.from(k), Buffer.from([7]), len, Buffer.from(v)]); }));
  const body = Buffer.from(JSON.stringify(payload));
  const pre = Buffer.alloc(12);
  pre.writeUInt32BE(16 + h.length + body.length, 0); pre.writeUInt32BE(h.length, 4); pre.writeUInt32BE(zlib.crc32(pre.subarray(0, 8)), 8);
  const all = Buffer.concat([pre, h, body]);
  const crc = Buffer.alloc(4); crc.writeUInt32BE(zlib.crc32(all));
  return Buffer.concat([all, crc]);
}

const enc = s => encodeURIComponent(s).replace(/[!'()*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase());
/** 重新计算 SigV4 并与 Authorization 比较；Bearer 只检查非空 */
function checkAWS(req, raw) {
  const a = req.headers.authorization ?? '';
  const deny = m => { throw new Fail(403, m, 'AccessDeniedException'); };
  if (a.startsWith('Bearer ')) { if (!good(bearer(req))) deny('Authentication failed: Please make sure your API Key is valid.'); return; }
  const m = /^AWS4-HMAC-SHA256 Credential=([^/]+)\/(\d{8})\/([^/]+)\/bedrock\/aws4_request, ?SignedHeaders=([^,]+), ?Signature=([0-9a-f]{64})$/.exec(a);
  if (!m) deny('Missing Authentication Token');
  const [, id, date, region, signed, sig] = m;
  if (id !== AWS.id) deny('The security token included in the request is invalid.');
  const names = signed.split(';'), amz = req.headers['x-amz-date'] ?? '';
  if (!names.includes('host') || !names.includes('x-amz-date') || !amz.startsWith(date) || (req.headers['x-amz-security-token'] && !names.includes('x-amz-security-token'))) deny('Signed headers are incomplete');
  const [path, qs = ''] = req.url.split('?');
  const query = [...new URLSearchParams(qs)].map(([k, v]) => `${enc(k)}=${enc(v)}`).sort().join('&');
  const hash = x => crypto.createHash('sha256').update(x).digest('hex'), mac = (k, d) => crypto.createHmac('sha256', k).update(d).digest();
  const canon = [req.method, path.split('/').map(enc).join('/'), query, ...names.map(n => `${n}:${(req.headers[n] ?? '').trim()}`), '', signed, hash(raw)].join('\n');
  const scope = `${date}/${region}/bedrock/aws4_request`;
  const key = ['bedrock', 'aws4_request'].reduce(mac, mac(mac('AWS4' + AWS.secret, date), region));
  if (mac(key, ['AWS4-HMAC-SHA256', amz, scope, hash(canon)].join('\n')).toString('hex') !== sig) deny('The request signature we calculated does not match the signature you provided.');
}

async function converse(res, b, model, stream) {
  need(b.messages?.length && b.messages[0].role === 'user', 'A conversation must start with a user message.');
  need(b.model === undefined && b.max_tokens === undefined, 'Malformed input request');
  const x = b.additionalModelRequestFields ?? {}, inf = b.inferenceConfig ?? {};
  if (/claude/.test(model)) checkClaude(model, x.thinking, inf.temperature !== undefined || inf.topP !== undefined, inf.maxTokens ?? 4096);
  b.messages.forEach((m, i) => m.content.forEach(c => {
    if (c.toolUse) need(/^[a-zA-Z0-9_-]{1,64}$/.test(c.toolUse.toolUseId), 'toolUseId failed to satisfy constraint');
    if (c.toolResult) need(b.messages[i - 1]?.content.some(y => y.toolUse?.toolUseId === c.toolResult.toolUseId), 'The toolResult blocks do not match the toolUse blocks of the previous turn.');
    if (c.toolUse || c.toolResult) need(b.toolConfig?.tools?.length, 'The toolConfig field must be defined when using toolUse and toolResult content blocks.');
  }));
  const users = b.messages.filter(m => m.role === 'user');
  const done = users.at(-1).content.some(c => c.toolResult);
  if (done && x.thinking) need(b.messages.at(-2).content[0]?.reasoningContent?.reasoningText?.signature === 'sig-fake', 'Expected `thinking` or `redacted_thinking`, but found `tool_use`.');
  const p = plan({ q: textOf(users.filter(m => m.content.some(c => c.text)).at(-1)?.content), n: b.messages.length, tools: (b.toolConfig?.tools ?? []).map(t => t.toolSpec.name), done });
  const u = usageOf(b, p);
  const usage = { inputTokens: u.in - u.cached, cacheReadInputTokens: u.cached, cacheWriteInputTokens: 0, outputTokens: u.out, totalTokens: u.in + u.out };
  const stopReason = p.tool ? 'tool_use' : 'end_turn';
  if (!stream) return json(res, { output: { message: { role: 'assistant', content: [...(x.thinking ? [{ reasoningContent: { reasoningText: { text: THOUGHT, signature: 'sig-fake' } } }] : []), ...(p.text ? [{ text: p.text }] : []), ...(p.tool ? [{ toolUse: { toolUseId: 'tooluse_fake1', name: p.tool.name, input: p.tool.args } }] : [])] } }, stopReason, usage, metrics: { latencyMs: 1 } });
  res.writeHead(200, { 'content-type': 'application/vnd.amazon.eventstream', 'x-amzn-requestid': crypto.randomUUID() });
  const ev = (t, d) => res.write(frame({ ':event-type': t, ':content-type': 'application/json', ':message-type': 'event' }, d));
  let i = 0;
  ev('messageStart', { role: 'assistant' });
  if (x.thinking) {
    ev('contentBlockDelta', { contentBlockIndex: i, delta: { reasoningContent: { text: THOUGHT } } });
    ev('contentBlockDelta', { contentBlockIndex: i, delta: { reasoningContent: { signature: 'sig-fake' } } });
    ev('contentBlockStop', { contentBlockIndex: i++ });
  }
  if (p.text) {
    for (const c of chunks(p.text)) { ev('contentBlockDelta', { contentBlockIndex: i, delta: { text: c } }); await sleep(delay); }
    if (p.fail) return res.end(frame({ ':exception-type': 'modelStreamErrorException', ':content-type': 'application/json', ':message-type': 'exception' }, { message: 'The model stream failed.' }));
    ev('contentBlockStop', { contentBlockIndex: i++ });
  }
  if (p.tool) {
    ev('contentBlockStart', { contentBlockIndex: i, start: { toolUse: { toolUseId: 'tooluse_fake1', name: p.tool.name } } });
    for (const c of chunks(JSON.stringify(p.tool.args))) ev('contentBlockDelta', { contentBlockIndex: i, delta: { toolUse: { input: c } } });
    ev('contentBlockStop', { contentBlockIndex: i });
  }
  ev('messageStop', { stopReason });
  ev('metadata', { usage, metrics: { latencyMs: 1 } });
  res.end();
}

// ---------- 路由 ----------

const json = (res, o, code = 200, h = {}) => { res.writeHead(code, { 'content-type': 'application/json', ...h }); res.end(JSON.stringify(o)); };
const sse = res => res.writeHead(200, { 'content-type': 'text/event-stream' });
const models = (...ids) => ({ object: 'list', data: ids.map(id => ({ id, object: 'model' })), has_more: false });

async function route(req, res, p, url, raw, entry) {
  const b = req.method === 'POST' && p !== '/token' ? JSON.parse(raw || '{}') : {};
  const h = req.headers;
  const set = (kind, model) => { Object.assign(entry, { kind, model, keys: Object.keys(b), thinking: b.thinking ?? b.reasoning ?? b.reasoning_effort ?? b.generationConfig?.thinkingConfig ?? b.additionalModelRequestFields, effort: b.output_config, headers: ['anthropic-version', 'anthropic-beta', 'http-referer', 'x-title'].filter(k => h[k]).map(k => `${k}: ${h[k]}`) }); };
  if (p === '/_fake/log') return json(res, log);
  if (p === '/_fake/service-account.json') return json(res, serviceAccount);
  if (p === '/search') return json(res, { results: [{ title: '猫的科普', url: 'https://example.com/cats', content: '猫是一种小型食肉哺乳动物。' }, { title: 'Cat facts', url: 'https://example.org/facts', content: 'Cats sleep 12 to 16 hours a day.' }] });
  if (p === '/token') { // 服务账号换令牌：验证 JWT 的签名与声明
    set('google-token');
    const f = new URLSearchParams(raw), [hd, cl, sg] = (f.get('assertion') ?? '').split('.');
    need(f.get('grant_type') === 'urn:ietf:params:oauth:grant-type:jwt-bearer' && sg, 'invalid_grant');
    const c = JSON.parse(Buffer.from(cl, 'base64url'));
    need(crypto.verify('sha256', Buffer.from(`${hd}.${cl}`), publicKey, Buffer.from(sg, 'base64url')), 'invalid_grant: Invalid JWT Signature.');
    need(c.iss === serviceAccount.client_email && c.scope?.includes('cloud-platform') && c.exp - c.iat <= 3600 && c.exp > Date.now() / 1000, 'invalid_grant: Invalid JWT');
    return json(res, { access_token: saToken, expires_in: 3599, token_type: 'Bearer' });
  }
  let m;
  // Bedrock
  if (p === '/foundation-models' || p === '/inference-profiles') {
    set('bedrock-list'); checkAWS(req, raw);
    return json(res, p === '/foundation-models' ? { modelSummaries: [{ modelId: 'anthropic.claude-sonnet-5-6-v1:0' }, { modelId: 'amazon.nova-pro-v1:0' }] } : { inferenceProfileSummaries: [{ inferenceProfileId: 'global.anthropic.claude-haiku-4-5-v1:0' }] });
  }
  if ((m = /^\/model\/([^/]+)\/(converse|converse-stream)$/.exec(p))) { set('bedrock', decodeURIComponent(m[1])); checkAWS(req, raw); return converse(res, b, entry.model, m[2] === 'converse-stream'); }
  // Azure
  if ((m = /^\/openai\/(v1|deployments\/([^/]+))\/(chat\/completions|responses)$/.exec(p))) {
    const model = m[2] ? decodeURIComponent(m[2]) : b.model;
    set(`azure-${m[2] ? 'legacy' : 'v1'}-${m[3]}`, model);
    if (!good(h['api-key'] ?? bearer(req))) throw new Fail(401, 'Access denied due to invalid subscription key or wrong API endpoint.');
    if (m[2]) need(url.searchParams.get('api-version'), 'Missing required query parameter: api-version'); else need(b.model, 'Missing model');
    if (/missing/.test(model)) throw new Fail(404, 'The API deployment for this resource does not exist.', 'DeploymentNotFound');
    return m[3] === 'responses' ? openaiResponses(res, b) : openaiChat(res, b, model, true);
  }
  // Gemini / Vertex
  if (p === '/v1beta/models') { set('gemini-list'); auth(good(h['x-goog-api-key']), 'API key not valid. Please pass a valid API key.'); return json(res, { models: ['gemini-3-flash-preview', 'gemini-2.5-pro'].map(n => ({ name: 'models/' + n, supportedGenerationMethods: ['generateContent'] })).concat({ name: 'models/embedding-fake', supportedGenerationMethods: ['embedContent'] }) }); }
  if ((m = /^\/(v1beta|v1)(\/projects\/([^/]+)\/locations\/([^/]+))?(\/publishers\/(google|anthropic))?\/models\/([^/:]+):(\w+)$/.exec(p))) {
    const [, ver, scoped, project, location, vertex, publisher, model, method] = m;
    set(vertex ? `vertex-${publisher}${scoped ? `-${project}-${location}` : '-express'}` : 'gemini', model);
    if (scoped) auth(good(bearer(req)) && /^ya29\./.test(bearer(req)) && !h['x-goog-api-key'], 'Request had invalid authentication credentials.');
    else if (!good(h['x-goog-api-key'])) throw vertex ? new Fail(401, 'API key not valid.') : new Fail(400, 'API key not valid. Please pass a valid API key.', 'INVALID_ARGUMENT');
    if (vertex) need(ver === 'v1', 'Vertex uses /v1 here');
    if (method === 'rawPredict' || method === 'streamRawPredict') {
      need(publisher === 'anthropic' && b.anthropic_version === 'vertex-2023-10-16' && b.model === undefined, 'anthropic_version: Field required');
      return anthropic(res, b, model);
    }
    need(publisher !== 'anthropic', 'Claude models use rawPredict');
    return gemini(res, b, model, method === 'streamGenerateContent');
  }
  // OpenRouter
  if (p.startsWith('/api/v1/')) {
    set('openrouter', b.model);
    if (p === '/api/v1/models') return json(res, { data: [{ id: 'fake/reasoner-1', name: 'Fake: Reasoner 1', context_length: 128000, architecture: { input_modalities: ['text'], output_modalities: ['text'] }, pricing: { prompt: '0.000001', completion: '0.000002' }, supported_parameters: ['tools', 'reasoning'] }] });
    auth(good(bearer(req)), 'No auth credentials found');
    if (p === '/api/v1/credits') return json(res, { data: { total_credits: 10, total_usage: 1.5 } });
    if (p === '/api/v1/key') return json(res, { data: { limit: 10, usage: 1.5, limit_remaining: 8.5 } });
    if (p === '/api/v1/chat/completions') return openaiChat(res, b, b.model, false, true);
  }
  // Anthropic 与 OpenAI 共用 /v1
  if (p === '/v1/messages' || (p === '/v1/models' && h['x-api-key'])) {
    set('anthropic', b.model);
    auth(good(h['x-api-key']), 'invalid x-api-key');
    need(h['anthropic-version'], 'anthropic-version: header is required');
    return p === '/v1/models' ? json(res, models('claude-opus-5-6', 'claude-haiku-4-5')) : anthropic(res, b, b.model);
  }
  if (['/v1/models', '/v1/chat/completions', '/v1/responses'].includes(p)) {
    set('openai' + p.slice(3), b.model);
    auth(good(bearer(req)), 'Incorrect API key provided.');
    if (p === '/v1/models') return json(res, models('gpt-4o', 'gpt-6-astra', 'deepseek-reasoner'));
    return p === '/v1/responses' ? openaiResponses(res, b) : openaiChat(res, b, b.model, false);
  }
  throw new Fail(404, 'not found: ' + p);
}

http.createServer(async (req, res) => {
  const url = new URL(req.url, 'http://x');
  const entry = { at: new Date().toISOString(), method: req.method, path: url.pathname, status: 200 };
  if (!url.pathname.startsWith('/_fake/')) { log.push(entry); if (log.length > 100) log.shift(); }
  const parts = [];
  for await (const d of req) parts.push(d);
  try { await route(req, res, url.pathname, url, Buffer.concat(parts).toString(), entry); } catch (e) {
    const status = e.status ?? 500, message = e.message;
    Object.assign(entry, { status, error: message });
    if (res.headersSent) return res.end();
    const kind = entry.kind ?? '';
    if (kind.startsWith('bedrock')) return json(res, { message }, status, { 'x-amzn-errortype': e.type ?? (status === 429 ? 'ThrottlingException' : status >= 500 ? 'InternalServerException' : 'ValidationException') });
    if (kind === 'anthropic' || kind.startsWith('vertex-anthropic')) return json(res, { type: 'error', error: { type: { 401: 'authentication_error', 429: 'rate_limit_error', 500: 'api_error' }[status] ?? 'invalid_request_error', message } }, status);
    json(res, { error: { code: status, message, type: e.type ?? (status === 401 ? 'invalid_api_key' : 'invalid_request_error') } }, status);
  }
}).listen(port, process.env.HOST || '127.0.0.1', () => console.log(`fake providers on :${port}`));
