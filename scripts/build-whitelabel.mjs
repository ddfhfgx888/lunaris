#!/usr/bin/env node
/**
 * Lunaris Turnkey White-Label Build & Release CLI
 *
 * Automates brand injection -> multi-platform compilation (Web, Windows Desktop, Android)
 * -> SHA-256 / SHA-512 release manifest generation for white-label deployments.
 *
 * Usage:
 *   node scripts/build-whitelabel.mjs \
 *     --name "Acme AI" \
 *     --accent "#2563EB" \
 *     --server "https://ai.acme.com" \
 *     --app-link-host "ai.acme.com" \
 *     --logo "./brand/logo.png" \
 *     --platforms "web,windows,android" \
 *     --dry-run
 */
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

function parseArgs(argv) {
  const out = {
    name: 'Lunaris',
    accent: '',
    logo: '',
    server: '',
    appLinkHost: '',
    platforms: ['web'],
    outDir: path.join(ROOT, 'dist-whitelabel'),
    dryRun: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    const next = () => argv[++i] ?? '';
    if (a === '--name') out.name = next();
    else if (a === '--accent') out.accent = next();
    else if (a === '--logo') out.logo = next();
    else if (a === '--server') out.server = next().replace(/\/+$/, '');
    else if (a === '--app-link-host') out.appLinkHost = next();
    else if (a === '--platforms') out.platforms = next().split(',').map(s => s.trim().toLowerCase()).filter(Boolean);
    else if (a === '--out') out.outDir = path.resolve(next());
    else if (a === '--dry-run') out.dryRun = true;
    else if (a === '--help' || a === '-h') {
      console.log('Usage: node scripts/build-whitelabel.mjs --name <Brand> [--accent #hex] [--logo path] [--server https://...] [--app-link-host host] [--platforms web,windows,android] [--out dir] [--dry-run]');
      process.exit(0);
    }
  }
  if (!out.appLinkHost && out.server) {
    try { out.appLinkHost = new URL(out.server).host; } catch { /* ignore */ }
  }
  return out;
}

function hashFile(file, algo) {
  const h = createHash(algo);
  h.update(fs.readFileSync(file));
  return h.digest('hex');
}

function escapeHtml(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function run(cmd, args, cwd, env = {}) {
  console.log(`\n> [${path.relative(ROOT, cwd) || '.'}] ${cmd} ${args.join(' ')}`);
  // Windows 下仅对 .cmd/.bat 使用 shell 执行，且先校验参数不含命令分隔符
  const needsShell = process.platform === 'win32' && /\.(cmd|bat)$/i.test(cmd);
  if (needsShell && args.some(a => /[&|<>^%\r\n]/.test(String(a)))) {
    throw new Error(`Unsafe shell metacharacter in argument: ${args.join(' ')}`);
  }
  execFileSync(cmd, args, { cwd, stdio: 'inherit', env: { ...process.env, ...env }, shell: needsShell });
}

function collectArtifact(file, platform) {
  const st = fs.statSync(file);
  return {
    platform,
    fileName: path.basename(file),
    filePath: file,
    sizeBytes: st.size,
    sha256: hashFile(file, 'sha256'),
    sha512Base64: createHash('sha512').update(fs.readFileSync(file)).digest('base64'),
  };
}

function main() {
  const cfg = parseArgs(process.argv.slice(2));
  fs.mkdirSync(cfg.outDir, { recursive: true });

  const brandConfig = {
    name: cfg.name,
    accent: cfg.accent || undefined,
    serverUrl: cfg.server || undefined,
    appLinkHost: cfg.appLinkHost || undefined,
    logoSource: cfg.logo ? path.resolve(cfg.logo) : undefined,
    generatedAt: new Date().toISOString(),
  };

  if (cfg.logo) {
    const src = path.resolve(cfg.logo);
    if (!fs.existsSync(src)) throw new Error(`Logo file not found: ${src}`);
    fs.copyFileSync(src, path.join(cfg.outDir, 'brand-logo' + path.extname(src)));
  }

  fs.writeFileSync(path.join(cfg.outDir, 'brand-config.json'), JSON.stringify(brandConfig, null, 2) + '\n', 'utf8');
  console.log('White-label configuration written to:', path.join(cfg.outDir, 'brand-config.json'));

  const artifacts = [];
  const npmCmd = process.platform === 'win32' ? 'npm.cmd' : 'npm';
  const envBrand = {
    LUNARIS_BRAND_NAME: cfg.name,
    ...(cfg.accent ? { LUNARIS_BRAND_ACCENT: cfg.accent } : {}),
    ...(cfg.server ? { LUNARIS_DEFAULT_SERVER: cfg.server, LUNARIS_BUILD_SERVER: cfg.server } : {}),
  };

  if (cfg.dryRun) {
    console.log('[dry-run] Planned platforms:', cfg.platforms.join(', '));
    console.log('[dry-run] Brand config:', JSON.stringify(brandConfig));
    return;
  }

  if (cfg.platforms.includes('web')) {
    run(npmCmd, ['run', 'build:web'], ROOT, envBrand);
    const webDist = path.join(ROOT, 'web', 'dist');
    const targetWeb = path.join(cfg.outDir, 'web');
    fs.cpSync(webDist, targetWeb, { recursive: true, force: true });
    const indexFile = path.join(targetWeb, 'index.html');
    if (fs.existsSync(indexFile) && cfg.name && cfg.name !== 'Lunaris') {
      const safeTitle = escapeHtml(cfg.name);
      const html = fs.readFileSync(indexFile, 'utf8').replace(/<title>.*?<\/title>/, () => `<title>${safeTitle}</title>`);
      fs.writeFileSync(indexFile, html, 'utf8');
    }
    artifacts.push({ platform: 'web', fileName: 'web/', filePath: targetWeb });
  }

  if (cfg.platforms.includes('windows')) {
    const deskDir = path.join(ROOT, 'windows', 'desktop');
    run(npmCmd, ['run', 'dist'], deskDir, envBrand);
    const releaseDir = path.join(deskDir, 'release');
    const exe = fs.readdirSync(releaseDir)
      .filter(f => /\.exe$/i.test(f) && !f.endsWith('.blockmap'))
      .sort((a, b) => fs.statSync(path.join(releaseDir, b)).mtimeMs - fs.statSync(path.join(releaseDir, a)).mtimeMs)[0];
    if (exe) {
      const dest = path.join(cfg.outDir, exe);
      fs.copyFileSync(path.join(releaseDir, exe), dest);
      artifacts.push(collectArtifact(dest, 'windows'));
    }
  }

  if (cfg.platforms.includes('android')) {
    const androidDir = path.join(ROOT, 'android');
    const gradle = process.platform === 'win32' ? 'gradlew.bat' : './gradlew';
    const args = [':app:assembleRelease'];
    if (cfg.server) args.push(`-PlunarisServer=${cfg.server}`);
    if (cfg.appLinkHost) args.push(`-PlunarisAppLinkHost=${cfg.appLinkHost}`);
    run(gradle, args, androidDir, envBrand);
    const apkDir = path.join(androidDir, 'app', 'build', 'outputs', 'apk', 'release');
    const apk = fs.readdirSync(apkDir).find(f => f.endsWith('.apk'));
    if (apk) {
      const dest = path.join(cfg.outDir, apk);
      fs.copyFileSync(path.join(apkDir, apk), dest);
      artifacts.push(collectArtifact(dest, 'android'));
    }
  }

  const manifest = {
    brand: brandConfig,
    artifacts,
  };
  const manifestPath = path.join(cfg.outDir, 'release-manifest.json');
  fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2) + '\n', 'utf8');
  console.log('\nWhite-label release manifest written to:', manifestPath);
}

main();
