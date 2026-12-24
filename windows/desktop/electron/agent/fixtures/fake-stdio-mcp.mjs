// 测试用的最小 stdio MCP 服务器：每行一条 JSON-RPC 消息，提供 echo 与 fail 两个工具。
import readline from 'node:readline';
const rl = readline.createInterface({ input: process.stdin });
const send = o => process.stdout.write(JSON.stringify(o) + '\n');
rl.on('line', line => {
  if (!line.trim()) return;
  const m = JSON.parse(line);
  if (m.id === undefined) return; // 通知
  const ok = result => send({ jsonrpc: '2.0', id: m.id, result });
  switch (m.method) {
    case 'initialize':
      return ok({ protocolVersion: m.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'fake-stdio', version: '0.1' } });
    case 'tools/list':
      return ok({ tools: [
        { name: 'echo', description: '原样返回 msg', inputSchema: { type: 'object', properties: { msg: { type: 'string' } }, required: ['msg'] } },
        { name: 'fail', description: '总是失败', inputSchema: { type: 'object', properties: {} } },
      ] });
    case 'tools/call':
      if (m.params.name === 'echo') return ok({ content: [{ type: 'text', text: `echo: ${m.params.arguments?.msg} ${process.env.FAKE_SUFFIX ?? ''}`.trim() }] });
      return ok({ content: [{ type: 'text', text: '出错了' }], isError: true });
    case 'ping':
      return ok({});
    default:
      send({ jsonrpc: '2.0', id: m.id, error: { code: -32601, message: 'not found' } });
  }
});
