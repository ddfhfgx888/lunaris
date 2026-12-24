import type { BrowserWindow } from 'electron';
import fs from 'node:fs';

interface Step { js?: string; wait?: number; shot?: string; log?: string }

/**
 * 开发 / 验收用：设置环境变量 LUNARIS_AUTOMATION=步骤文件.json 时，窗口加载完后依次执行步骤（执行脚本、等待、截图）并退出。
 * 不会在正常使用中触发。截图直接取自窗口内容，不会打扰桌面。
 */
export async function runAutomation(win: BrowserWindow, file: string, quit: () => void) {
  const log = (m: string) => fs.appendFileSync(file + '.log', m + '\n');
  // Electron 新旧版本的参数形式不同：新版把信息放在事件对象上，旧版是位置参数
  win.webContents.on('console-message', (...args: any[]) => {
    const d = typeof args[0]?.message === 'string' ? args[0] : { level: args[1], message: args[2], lineNumber: args[3], sourceId: args[4] };
    const level = typeof d.level === 'number' ? d.level : ({ info: 1, warning: 2, error: 3 } as Record<string, number>)[d.level] ?? 0;
    if (level >= 2) log(`CONSOLE[${d.level}] ${d.message} (${String(d.sourceId ?? '').split('/').pop()}:${d.lineNumber})`);
  });
  win.webContents.on('render-process-gone', (_e, d) => log('RENDER GONE ' + d.reason));
  try {
    const steps: Step[] = JSON.parse(fs.readFileSync(file, 'utf8'));
    await new Promise<void>(r => (win.webContents.isLoading() ? win.webContents.once('did-finish-load', () => r()) : r()));
    await new Promise(r => setTimeout(r, 1500));
    for (const s of steps) {
      if (s.js) {
        try { const r = await win.webContents.executeJavaScript(s.js); if (r !== undefined) log(JSON.stringify(r)); }
        catch (e) { log('JS ERR ' + (e as Error).message); }
      }
      if (s.wait) await new Promise(r => setTimeout(r, s.wait));
      if (s.shot) fs.writeFileSync(s.shot, (await win.webContents.capturePage()).toPNG());
    }
  } catch (e) { log('ERR ' + (e as Error).stack); }
  quit();
}
