// 开发用的假 MCP 服务器（Streamable HTTP），提供 echo 与 time 两个工具。
import http from 'node:http';
const port = Number(process.env.PORT ?? 9200);
const tools = [
  { name: 'echo', description: '原样返回 msg', inputSchema: { type: 'object', properties: { msg: { type: 'string' } }, required: ['msg'] } },
  { name: 'time', description: '返回当前时间', inputSchema: { type: 'object', properties: {} } },
];
http.createServer((req, res) => {
  let body = '';
  req.on('data', c => (body += c));
  req.on('end', () => {
    if (req.method !== 'POST') { res.writeHead(405).end(); return; }
    const m = JSON.parse(body || '{}');
    const send = result => {
      res.writeHead(200, { 'Content-Type': 'application/json', 'Mcp-Session-Id': 'dev-session' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: m.id, result }));
    };
    if (m.method === 'initialize') return send({ protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'fake-mcp', version: '0.1' } });
    if (m.method === 'notifications/initialized') { res.writeHead(202).end(); return; }
    if (m.method === 'tools/list') return send({ tools });
    if (m.method === 'tools/call') {
      const { name, arguments: a } = m.params;
      const text = name === 'echo' ? `echo: ${a?.msg}` : new Date().toISOString();
      return send({ content: [{ type: 'text', text }] });
    }
    res.writeHead(404).end();
  });
}).listen(port, '127.0.0.1', () => console.log('fake mcp on', port));
