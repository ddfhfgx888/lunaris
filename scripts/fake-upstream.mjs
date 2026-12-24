// 开发用的假 OpenAI 兼容上游 + 假 Tavily 搜索，用于不接真实供应商时联调。
//   含 "search"   → 调用 web_search 工具，随后带 [1] 引用作答
//   含 "artifact" → 输出一个 HTML artifact
//   含 "long"     → 慢速流式输出 12 段长文字
//   标题请求      → 用户第一句话的前 12 个字
//   其余          → 回显用户最后一句话
import http from 'node:http';
const port = Number(process.env.PORT ?? 9100);
const sleep = ms => new Promise(r => setTimeout(r, ms));

http.createServer((req, res) => {
  if (req.method === 'GET' && req.url.endsWith('/models')) {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ object: 'list', data: ['gpt-4o', 'o3-mini', 'claude-sonnet-4', 'deepseek-reasoner', 'qwen3-32b', 'my-custom-model'].map(id => ({ id, object: 'model' })) }));
    return;
  }
  let body = '';
  req.on('data', c => (body += c));
  req.on('end', async () => {
    if (req.method === 'POST' && req.url.endsWith('/audio/transcriptions')) {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ text: '这是一段语音识别出来的文字' }));
      return;
    }
    if (req.method === 'POST' && req.url.endsWith('/audio/speech')) {
      // 一小段合法的 MP3 帧头 + 静音数据，足够客户端当作音频解码
      const frame = Buffer.concat([Buffer.from([0xff, 0xfb, 0x90, 0x64]), Buffer.alloc(413)]);
      res.writeHead(200, { 'Content-Type': 'audio/mpeg' });
      res.end(Buffer.concat([frame, frame, frame]));
      return;
    }
    if (req.method === 'POST' && req.url === '/search') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ results: [
        { title: '猫的科普', url: 'https://example.com/cats', content: '猫是一种小型食肉哺乳动物，常被作为宠物饲养。' },
        { title: 'Cat facts', url: 'https://example.org/facts', content: 'Cats sleep 12 to 16 hours a day.' },
      ] }));
      return;
    }
    if (req.method !== 'POST' || !req.url.endsWith('/chat/completions')) { res.writeHead(404).end(); return; }
    const { messages, tools } = JSON.parse(body);
    const textOf = m => (typeof m.content === 'string' ? m.content : m.content?.find?.(p => p.type === 'text')?.text ?? '');
    const last = textOf(messages.filter(m => m.role === 'user').at(-1) ?? {});
    const hasToolMsg = messages.some(m => m.role === 'tool');
    res.writeHead(200, { 'Content-Type': 'text/event-stream' });
    const send = o => res.write(`data: ${JSON.stringify(o)}\n\n`);
    const say = async text => { for (const ch of text) { send({ choices: [{ delta: { content: ch } }] }); await sleep(8); } };

    const has = n => tools?.some(t => t.function.name === n);
    const call = (name, args) => {
      send({ choices: [{ delta: { tool_calls: [{ index: 0, id: 'call_' + name, function: { name, arguments: JSON.stringify(args) } }] } }] });
    };
    if (messages.some(m => m.role === 'system' && textOf(m).includes('起一个简短的标题'))) {
      // 标题请求的正文是“用户：…\n助手：…”，不能再按下面的关键词走，否则标题会是长回复的开头
      await say([...last.split('\n')[0].replace(/^用户：/, '')].slice(0, 12).join('').trim());
    } else if (!hasToolMsg && has('spawn_thread') && last.includes('spawn')) {
      call('spawn_thread', { title: '调研：' + last.slice(0, 12), task: '请调研并用三句话总结：' + last });
    } else if (!hasToolMsg && has('request_decision') && last.includes('decide')) {
      call('request_decision', { question: '要用方案 A 还是方案 B？', options: ['方案 A', '方案 B'] });
    } else if (!hasToolMsg && has('save_to_library') && last.includes('save file')) {
      call('save_to_library', { path: 'notes/summary.md', content: '# 摘要\n\n这是助手保存的文件。' });
    } else if (!hasToolMsg && has('sandbox_exec') && last.includes('run command')) {
      call('sandbox_exec', { command: 'echo hello from sandbox && uname -sr && pwd' });
    } else if (!hasToolMsg && has('load_skill') && last.includes('use skill')) {
      call('load_skill', { name: 'pdf-helper' });
    } else if (!hasToolMsg && has('mcp__fake__echo') && last.includes('use mcp')) {
      call('mcp__fake__echo', { msg: '你好 MCP' });
    } else if (!hasToolMsg && tools?.some(t => t.function.name === 'web_search') && last.includes('search')) {
      send({ choices: [{ delta: { tool_calls: [{ index: 0, id: 'call_1', function: { name: 'web_search', arguments: '{"query":' } }] } }] });
      send({ choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: '"cats"}' } }] } }] });
    } else if (hasToolMsg) {
      const t = messages.filter(m => m.role === 'tool').at(-1)?.content ?? '';
      await say(t.includes('[1]') ? '根据搜索结果，猫每天睡 12 到 16 小时 [2]，常被当作宠物 [1]。' : `工具返回：

\`\`\`
${t}
\`\`\``);
    } else if (last.includes('artifact')) {
      await say('好的，这是一个小页面：\n\n<artifact identifier="hello" type="html" title="问候页面">\n<!doctype html><html><body style="font-family:sans-serif;display:grid;place-items:center;height:100vh"><h1 id="t">你好，世界</h1><script>document.getElementById("t").style.color="tomato"</script></body></html>\n</artifact>\n\n已生成。');
    } else if (last.includes('long')) {
      // 长回复：12 段慢速流式，用于测试客户端滚动与“新消息”按钮
      for (let i = 1; i <= 12; i++) {
        await say(`第 ${i} 段：这是一段用来测试流式输出与滚动行为的较长文字，内容没有实际意义，只是为了把页面撑高。\n\n`);
        await sleep(400);
      }
    } else {
      send({ choices: [{ delta: { reasoning_content: '先理解问题。' } }] });
      await say(`你说的是：**${last}**\n\n- 这是一条假回复\n- 共 ${messages.length} 条上下文\n\n\`\`\`js\nconsole.log("hi")\n\`\`\``);
    }
    send({ choices: [], usage: { prompt_tokens: 5, completion_tokens: 20 } });
    res.end('data: [DONE]\n\n');
  });
}).listen(port, process.env.HOST || '127.0.0.1', () => console.log('fake upstream on', port));
