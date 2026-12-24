import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildMacApplyScript,
  compareVersions,
  parseLatestMacYml,
  resolveMacInstallTarget,
  sha512Ok,
  shellSingleQuote,
  shouldCleanPendingStage,
  updateUrlOk,
} from './updaterMac.ts';

test('更新只走 HTTPS，缺少校验值就拒绝', () => {
  assert.equal(updateUrlOk('https://chat.example.com/updates'), true);
  assert.equal(updateUrlOk('http://127.0.0.1:8080/updates'), true);
  assert.equal(updateUrlOk('http://chat.example.com/updates'), false);
  assert.equal(updateUrlOk('http://localhost.example.com/updates'), false);
  assert.equal(updateUrlOk('file:///c:/x'), false);
  assert.equal(sha512Ok('', 'abc'), false);
  assert.equal(sha512Ok('abd', 'abc'), false);
  assert.equal(sha512Ok('abc', 'abc'), true);
});

test('parseLatestMacYml: 解析官方 arm64 与 intel 渠道清单', () => {
  const yml = `version: 0.2.25
files:
  - url: "files/Lunaris-0.2.25-mac-arm64.zip"
    sha512: abc123==
    size: 151593335
path: "files/Lunaris-0.2.25-mac-arm64.zip"
sha512: abc123==
releaseDate: "2026-12-06T14:18:29Z"
releaseNotes: "1. 修复更新\\n2. 优化体验"
`;
  const arm = parseLatestMacYml(yml, 'https://old.example.com/api/v1/updates/macos');
  assert.deepEqual(arm, {
    version: '0.2.25',
    url: 'https://old.example.com/api/v1/updates/macos/files/Lunaris-0.2.25-mac-arm64.zip',
    sha512: 'abc123==',
    size: 151593335,
    notes: '1. 修复更新\n2. 优化体验',
  });

  const intel = parseLatestMacYml(yml, 'https://old.example.com/api/v1/updates/macos?channel=intel');
  assert.equal(intel?.url, 'https://old.example.com/api/v1/updates/macos/files/Lunaris-0.2.25-mac-arm64.zip?channel=intel');
});

test('parseLatestMacYml: 支持外部绝对地址且忽略无效清单', () => {
  const abs = parseLatestMacYml(
    `version: 0.3.0\npath: "https://cdn.example.com/Lunaris-0.3.0-mac-arm64.zip"\nsha512: xyz==\nsize: 42\n`,
    'https://old.example.com/api/v1/updates/macos',
  );
  assert.equal(abs?.url, 'https://cdn.example.com/Lunaris-0.3.0-mac-arm64.zip');
  assert.equal(parseLatestMacYml('invalid yaml', 'https://old.example.com/api/v1/updates/macos'), null);
});

test('compareVersions: 正确比较三位版本与预发布后缀', () => {
  assert.ok(compareVersions('0.2.23', '0.2.24') < 0);
  assert.ok(compareVersions('0.2.24', '0.2.24') === 0);
  assert.ok(compareVersions('0.2.25', '0.2.24') > 0);
  assert.ok(compareVersions('0.2.9', '0.2.10') < 0);
  assert.ok(compareVersions('0.2.24-beta.1', '0.2.24') === 0);
});

test('resolveMacInstallTarget: 标准 /Applications 与自定义目录原地替换', () => {
  assert.deepEqual(
    resolveMacInstallTarget('/Applications/Lunaris.app/Contents/MacOS/Lunaris'),
    {
      targetApp: '/Applications/Lunaris.app',
      runningApp: '/Applications/Lunaris.app',
      redirected: false,
    },
  );
  assert.deepEqual(
    resolveMacInstallTarget('/Users/alice/Applications/Lunaris.app/Contents/MacOS/Lunaris', { targetDirWritable: true }),
    {
      targetApp: '/Users/alice/Applications/Lunaris.app',
      runningApp: '/Users/alice/Applications/Lunaris.app',
      redirected: false,
    },
  );
  assert.equal(resolveMacInstallTarget('/usr/local/bin/lunaris'), null);
});

test('resolveMacInstallTarget: App Translocation 与只读 DMG 自动重定向到 /Applications/Lunaris.app', () => {
  const translocated = resolveMacInstallTarget(
    '/private/var/folders/xx/abc/T/AppTranslocation/1111-2222/d/Lunaris.app/Contents/MacOS/Lunaris',
  );
  assert.deepEqual(translocated, {
    targetApp: '/Applications/Lunaris.app',
    runningApp: '/private/var/folders/xx/abc/T/AppTranslocation/1111-2222/d/Lunaris.app',
    redirected: true,
  });

  const dmgReadOnly = resolveMacInstallTarget(
    '/Volumes/Lunaris 0.2.24/Lunaris.app/Contents/MacOS/Lunaris',
    { targetDirWritable: false },
  );
  assert.deepEqual(dmgReadOnly, {
    targetApp: '/Applications/Lunaris.app',
    runningApp: '/Volumes/Lunaris 0.2.24/Lunaris.app',
    redirected: true,
  });

  const externalWritable = resolveMacInstallTarget(
    '/Volumes/DataSSD/Apps/Lunaris.app/Contents/MacOS/Lunaris',
    { targetDirWritable: true },
  );
  assert.deepEqual(externalWritable, {
    targetApp: '/Volumes/DataSSD/Apps/Lunaris.app',
    runningApp: '/Volumes/DataSSD/Apps/Lunaris.app',
    redirected: false,
  });
});

test('shellSingleQuote: 安全转义单引号、空格与特殊字符', () => {
  assert.equal(shellSingleQuote('/Applications/Lunaris.app'), "'/Applications/Lunaris.app'");
  assert.equal(shellSingleQuote("/Users/O'Brien/My $Apps/Lunaris.app"), "'/Users/O'\\''Brien/My $Apps/Lunaris.app'");
});

test('shouldCleanPendingStage: 已安装或过期暂存可清理，刚下载的新版暂存不误删', () => {
  const now = 1_700_000_000_000;
  assert.equal(shouldCleanPendingStage('lunaris-upd-0.2.24-abc', '0.2.24', now - 1000, now), true);
  assert.equal(shouldCleanPendingStage('lunaris-upd-0.2.23-abc', '0.2.24', now - 1000, now), true);
  assert.equal(shouldCleanPendingStage('lunaris-upd-0.2.25-abc', '0.2.24', now - 60_000, now), false);
  assert.equal(shouldCleanPendingStage('lunaris-upd-0.2.25-abc', '0.2.24', now - 25 * 3600_000, now), true);
});

test('buildMacApplyScript: 包含安全 argv 提权、ditto 跨卷兜底、lsregister 与失败访达提示', () => {
  const sh = buildMacApplyScript();
  assert.ok(sh.startsWith('#!/bin/sh\n'));
  assert.ok(sh.includes('on run argv'));
  assert.ok(sh.includes('with administrator privileges'));
  assert.ok(sh.includes('/usr/bin/ditto'));
  assert.ok(sh.includes('lsregister -f'));
  assert.ok(sh.includes('/usr/bin/open -R "$NEW_APP"'));
  assert.ok(sh.includes('display alert'));
  assert.ok(!sh.includes("'$TARGET_APP'"), '禁止直接把路径拼进 osascript 字符串');
});
