// Build a matched CLI + OpenCode pair. npm verifies tarball integrity and skips lifecycle scripts.
import { execFileSync } from 'node:child_process';
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const root = import.meta.dirname;
const version = '1.19.6';
const host = (process.platform === 'win32' ? 'windows' : process.platform) + '-' + (process.arch === 'x64' ? 'amd64' : process.arch);
const targets = process.argv.slice(2);
for (const target of targets.length ? targets : [host]) {
  if (!/^(windows-amd64|(linux|darwin)-(amd64|arm64))$/.test(target)) throw Error('Unsupported target ' + target);
  const [GOOS, GOARCH] = target.split('-');
  const arch = GOARCH === 'amd64' ? 'x64' : GOARCH;
  const ext = GOOS === 'windows' ? '.exe' : '';
  const pkg = 'opencode-' + GOOS + '-' + arch;
  const work = mkdtempSync(join(tmpdir(), 'lunaris-build-'));
  try {
    execFileSync('go', ['build', '-trimpath', '-buildvcs=false', '-o', join(work, 'lunaris' + ext), '.'], {
      cwd: join(root, 'app'), stdio: 'inherit', env: { ...process.env, GOOS, GOARCH, CGO_ENABLED: '0' },
    });
    execFileSync(process.execPath, [process.env.npm_execpath, 'pack', '--ignore-scripts', '--silent', pkg + '@' + version], { cwd: work, stdio: 'inherit' });
    execFileSync('tar', ['-xzf', pkg + '-' + version + '.tgz', 'package/bin/opencode' + ext], { cwd: work, stdio: 'inherit' });
    const dist = join(root, 'native');
    const desktop = join(root, '../windows/desktop/bin', ({ windows: 'win', darwin: 'mac' }[GOOS] ?? GOOS) + '-' + arch);
    mkdirSync(dist, { recursive: true });
    mkdirSync(desktop, { recursive: true });
    copyFileSync(join(root, 'OpenCode-LICENSE.txt'), join(desktop, 'OpenCode-LICENSE.txt'));
    for (const [name, src] of [['lunaris', join(work, 'lunaris' + ext)], ['opencode', join(work, 'package', 'bin', 'opencode' + ext)]]) {
      const dest = join(desktop, (name === 'lunaris' ? name : 'lunaris-opencode') + ext);
      copyFileSync(src, join(dist, name + '-' + target + ext));
      copyFileSync(src, dest);
      chmodSync(dest, 0o755);
    }
    console.log('Built Lunaris + OpenCode ' + version + ' for ' + target);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}
