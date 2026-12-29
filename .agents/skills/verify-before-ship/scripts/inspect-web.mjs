// Headless Chrome DevTools Protocol visual + console + network inspector
// Usage: node inspect-web.mjs <outDir> <url1> [url2 ...]
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const CHROME = process.env.CHROME_PATH || (
  process.platform === 'win32'
    ? 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe'
    : process.platform === 'darwin'
      ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
      : 'google-chrome'
);
const PORT = Number(process.env.CDP_PORT || 9333);
const WAIT_MS = Number(process.env.INSPECT_WAIT_MS || 6000);
const OUT_DIR = process.argv[2] || '.';
const URLS = process.argv.slice(3);
if (!URLS.length) {
  console.error('Usage: node inspect-web.mjs <outDir> <url1> [url2 ...]');
  process.exit(1);
}

const userDataDir = path.join(OUT_DIR, 'chrome-prof-' + Date.now());
fs.mkdirSync(userDataDir, { recursive: true });

const proc = spawn(CHROME, [
  '--headless=new',
  `--remote-debugging-port=${PORT}`,
  `--user-data-dir=${userDataDir}`,
  '--window-size=430,860',
  '--use-gl=angle',
  '--use-angle=swiftshader-webgl',
  '--enable-webgl',
  '--enable-unsafe-swiftshader',
  '--ignore-gpu-blocklist',
  '--no-first-run',
  '--no-default-browser-check',
  'about:blank',
], { stdio: 'ignore' });

async function waitForJSON(url, timeoutMs = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const r = await fetch(url);
      if (r.ok) return await r.json();
    } catch {}
    await new Promise(r => setTimeout(r, 250));
  }
  throw new Error('Timeout waiting for Chrome DevTools at ' + url);
}

try {
  const list = await waitForJSON(`http://127.0.0.1:${PORT}/json/list`);
  const page = list.find(t => t.type === 'page') || list[0];
  if (!page?.webSocketDebuggerUrl) throw new Error('No page target found');

  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

  let seq = 0;
  const pending = new Map();
  const events = [];
  ws.onmessage = e => {
    const msg = JSON.parse(e.data);
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) reject(new Error(msg.error.message));
      else resolve(msg.result);
    } else if (msg.method) {
      events.push(msg);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });

  await send('Page.enable');
  await send('Runtime.enable');
  await send('Log.enable');
  await send('Network.enable');
  await send('Emulation.setDeviceMetricsOverride', { width: 412, height: 860, deviceScaleFactor: 2, mobile: true });

  for (let i = 0; i < URLS.length; i++) {
    const targetUrl = URLS[i];
    events.length = 0;
    console.log(`\n=== INSPECTING [${i}] ${targetUrl} ===`);
    await send('Page.navigate', { url: targetUrl });
    await new Promise(r => setTimeout(r, WAIT_MS));

    const evalRes = await send('Runtime.evaluate', {
      expression: `(() => {
        const c = document.querySelector('canvas');
        const root = document.getElementById('root');
        return {
          href: location.href,
          title: document.title,
          rootHtmlLen: root ? root.innerHTML.length : -1,
          canvas: c ? {
            width: c.width,
            height: c.height,
            clientW: c.clientWidth,
            clientH: c.clientHeight,
            opacity: getComputedStyle(c).opacity,
            ready: c.dataset.ready || null,
          } : null,
        };
      })()`,
      returnByValue: true,
    });
    console.log('DOM_STATE:', JSON.stringify(evalRes.result?.value, null, 2));

    const consoleLogs = events
      .filter(e => e.method === 'Runtime.consoleAPICalled' || e.method === 'Runtime.exceptionThrown' || e.method === 'Log.entryAdded')
      .map(e => {
        if (e.method === 'Runtime.exceptionThrown') return `EXCEPTION: ${e.params?.exceptionDetails?.text} ${e.params?.exceptionDetails?.exception?.description || ''}`;
        if (e.method === 'Log.entryAdded') return `LOG[${e.params?.entry?.level}]: ${e.params?.entry?.text}`;
        return `CONSOLE[${e.params?.type}]: ${(e.params?.args || []).map(a => a.value ?? a.description ?? '').join(' ')}`;
      });
    console.log('CONSOLE_LOGS:', JSON.stringify(consoleLogs, null, 2));

    const netErrs = events
      .filter(e => (e.method === 'Network.responseReceived' && e.params?.response?.status >= 400) || e.method === 'Network.loadingFailed')
      .map(e => e.method === 'Network.loadingFailed'
        ? `NET_FAIL: ${e.params?.errorText} (${e.params?.type})`
        : `HTTP_${e.params?.response?.status}: ${e.params?.response?.url}`);
    console.log('NET_ERRORS:', JSON.stringify(netErrs, null, 2));

    const shot = await send('Page.captureScreenshot', { format: 'png' });
    const pngPath = path.join(OUT_DIR, `web-inspect-${i}.png`);
    fs.writeFileSync(pngPath, Buffer.from(shot.data, 'base64'));
    console.log('SCREENSHOT_SAVED:', pngPath);
  }
  ws.close();
} finally {
  proc.kill();
  try { fs.rmSync(userDataDir, { recursive: true, force: true }); } catch {}
}
