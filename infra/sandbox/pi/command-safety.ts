// 命令安全检查：AI 要执行的命令能不能不问用户就放行。
// 高级编码（Pi 的 lunaris-guard.ts，云端沙箱与桌面端共用）和桌面端内置引擎（electron/agent/tools.ts）用同一份规则。
//
// 做法是“看得懂且确定无害才放行”，而不是罗列危险命令：
//   - 把命令拆成一条条简单命令（管道、分号、括号、脚本块都拆开），逐条按名字与参数判断；
//   - 删除、清空、格式化、提权等一律询问（destructive）；
//   - 内容要运行时才知道的写法（变量当命令名、Invoke-Expression、python -c、.NET 方法……）一律询问（opaque）；
//   - 参数里任何可能指向授权目录之外的路径都询问（outside / sensitive），符号链接与联接点按真实位置算；
//   - 不认识的程序询问（unknown）。
// Turbo 档本来就允许访问其它目录与运行任意程序，因此不看 outside 与 unknown，其余照旧。
//
// 边界：npm test、python build.py 这类运行项目自己代码的命令会放行，代码里做什么这里看不到；要完全隔离请用云端沙箱。

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";

export type RiskKind = "destructive" | "opaque" | "outside" | "sensitive" | "unknown";
export interface CommandRisk { kind: RiskKind; detail: string }
export interface CommandContext {
  shell: "powershell" | "posix";
  /** 授权目录 */
  roots: string[];
  cwd: string;
  turbo?: boolean;
  /** 敏感位置（系统目录、密钥等）的说明；返回 null 表示普通路径 */
  riskyPath?: (abs: string) => string | null;
}

const isWin = process.platform === "win32";
const fold = (p: string) => (isWin || process.platform === "darwin" ? p.toLowerCase() : p);

/** 解开符号链接 / 联接点后的真实位置；不存在的部分原样接在最近的已存在祖先后面。指向不存在目标的链接也会解开。 */
export function realPathOf(full: string, depth = 0): string {
  const rest: string[] = [];
  let cur = path.resolve(full);
  for (;;) {
    try {
      return path.join(fs.realpathSync.native(cur), ...rest.reverse());
    } catch {
      try {
        if (depth < 16 && fs.lstatSync(cur).isSymbolicLink()) {
          const target = path.resolve(path.dirname(cur), fs.readlinkSync(cur));
          return realPathOf(path.join(target, ...rest.reverse()), depth + 1);
        }
      } catch { /* 不存在 */ }
      const parent = path.dirname(cur);
      if (parent === cur) return path.resolve(full);
      rest.push(path.basename(cur));
      cur = parent;
    }
  }
}

/** full 的真实位置是否在任一授权目录（的真实位置）内。 */
export function reallyInside(roots: string[], full: string): boolean {
  const f = fold(realPathOf(full));
  return roots.some(r => {
    const root = fold(realPathOf(r)).replace(/[\\/]+$/, "");
    return f === root || f.startsWith(root + path.sep) || (root === "" && f.startsWith(path.sep));
  });
}

// ---------- 分词 ----------

const VAR = "\uFFFC"; // 运行时才知道的内容
interface Word { t: "word"; v: string; quoted: boolean; vars: boolean; startVar: string; sub?: boolean; block?: boolean }
const word = (v: string): Word => ({ t: "word", v, quoted: false, vars: false, startVar: "" });
type Tok = Word | { t: "op"; v: string };

class Opaque extends Error {}

function envValue(name: string): string | undefined {
  const hit = Object.keys(process.env).find(k => k === name || (isWin && k.toLowerCase() === name.toLowerCase()));
  return hit ? process.env[hit] : undefined;
}

/** i 指向 "("，返回与之配对的 ")" 的位置；跳过引号与嵌套的 $( )。 */
function closing(src: string, i: number, ps: boolean): number {
  const esc = ps ? "`" : "\\";
  const quoted = (j: number): number => { // j 指向起始双引号，返回结束双引号
    for (j++; j < src.length; j++) {
      if (src[j] === esc) j++;
      else if (src[j] === '"') return j;
      else if (src[j] === "$" && src[j + 1] === "(") j = closing(src, j + 1, ps);
    }
    throw new Opaque("引号没有结束");
  };
  let depth = 0;
  for (; i < src.length; i++) {
    const c = src[i];
    if (c === esc) i++;
    else if (c === "'") { i = src.indexOf("'", i + 1); if (i < 0) break; }
    else if (c === '"') i = quoted(i);
    else if (c === "(") depth++;
    else if (c === ")" && --depth === 0) return i;
  }
  throw new Opaque("括号不匹配");
}

/** 返回 tokens、嵌套的子命令，以及去掉字符串内容与注释后的源码（masked，只用于 PowerShell 的方法调用检查）。 */
function tokenize(src: string, ps: boolean, cwd: string): { toks: Tok[]; masked: string; subs: string[] } {
  const subs: string[] = [];
  if (ps) src = src.replace(/[\u2013\u2014\u2015]/g, "-").replace(/[\u2018\u2019\u201a\u201b]/g, "'").replace(/[\u201c\u201d\u201e]/g, '"'); // PowerShell 把这些当普通横线与引号
  const toks: Tok[] = [];
  let masked = "";
  let w: Word | null = null;
  const nest: string[] = [];
  const cur = (): Word => (w ??= { t: "word", v: "", quoted: false, vars: false, startVar: "" });
  const end = () => { if (w) { toks.push(w); w = null; } };
  const op = (v: string) => { end(); toks.push({ t: "op", v }); };
  const n = src.length;
  let i = 0;

  /** 处理 i 处的 $；inQuote 表示在双引号里。 */
  const dollar = (inQuote: boolean) => {
    const next = src[i + 1] ?? "";
    if (next === "(") {
      const close = closing(src, i + 1, ps);
      if (!ps && src[i + 2] === "(") throw new Opaque("使用了算术展开");
      subs.push(src.slice(i + 2, close)); // 嵌套的命令单独按同样的规则检查
      const c = cur(); c.v += VAR; c.vars = true;
      masked += "$()"; i = close + 1;
      return;
    }
    if (!ps && (next === "'" || next === '"') && !inQuote) throw new Opaque("使用了转义字符串");
    let name = "", len = 0;
    if (next === "{") {
      const close = src.indexOf("}", i);
      if (close < 0) throw new Opaque("变量写法不完整");
      name = src.slice(i + 2, close); len = close - i + 1;
      if (!/^[\w:]+$/.test(name)) { if (!ps) throw new Opaque("变量带有运算"); }
    } else {
      const m = (ps ? /^\$((?:[A-Za-z]+:)?\w+|[?^$])/ : /^\$(\w+|[?@*#!$-])/).exec(src.slice(i, i + 200));
      if (!m) { cur().v += "$"; masked += "$"; i++; return; }
      name = m[1]; len = m[0].length;
    }
    masked += src.slice(i, i + len);
    i += len;
    const c = cur();
    const first = c.v === "" && !c.quoted && !inQuote;
    if (first) c.startVar = name;
    const low = name.toLowerCase();
    let val: string | undefined;
    if (ps ? low === "home" : name === "HOME") val = os.homedir();
    else if (ps ? low === "pwd" : name === "PWD") val = cwd;
    else if (ps && low.startsWith("env:")) val = envValue(name.slice(4));
    else if (!ps && /^[A-Za-z_]/.test(name)) val = envValue(name);
    if (val === undefined || src[i] === "=") { c.v += VAR; c.vars = true; } else c.v += val;
  };

  while (i < n) {
    const ch = src[i];
    if (ch === "\n" || ch === "\r") { op(";"); masked += "\n"; i++; continue; }
    if (/\s/.test(ch)) { end(); masked += " "; i++; continue; }
    if (ch === "#" && !w) { while (i < n && src[i] !== "\n") i++; continue; }
    if (ps && ch === "<" && src[i + 1] === "#") {
      const close = src.indexOf("#>", i);
      if (close < 0) throw new Opaque("注释没有结束");
      end(); i = close + 2; continue;
    }
    if (ps && ch === "@" && !w && (src[i + 1] === "'" || src[i + 1] === '"') && /^[ \t]*\r?\n/.test(src.slice(i + 2, i + 400))) {
      const q = src[i + 1];
      const m = new RegExp(`\\r?\\n${q}@`).exec(src.slice(i + 2));
      if (!m) throw new Opaque("多行字符串没有结束");
      const text = src.slice(i + 2, i + 2 + m.index);
      if (q === '"' && /\$\(/.test(text)) throw new Opaque("字符串里嵌套了命令");
      const c = cur(); c.v += "\n" + text; c.quoted = true; c.vars ||= q === '"' && text.includes("$");
      masked += q + q; i += 2 + m.index + m[0].length; continue;
    }
    if (ch === "'") {
      let s = "";
      for (i++; ; i++) {
        if (i >= n) throw new Opaque("引号没有结束");
        if (src[i] === "'") { if (ps && src[i + 1] === "'") { s += "'"; i++; continue; } break; }
        s += src[i];
      }
      i++;
      const c = cur(); c.v += s; c.quoted = true; masked += "''"; continue;
    }
    if (ch === '"') {
      const c = cur(); c.quoted = true; masked += '"';
      for (i++; ; ) {
        if (i >= n) throw new Opaque("引号没有结束");
        const x = src[i];
        if (x === '"') { if (ps && src[i + 1] === '"') { c.v += '"'; i += 2; continue; } i++; break; }
        if (x === (ps ? "`" : "\\")) { c.v += src[i + 1] ?? ""; i += 2; continue; }
        if (!ps && x === "`") throw new Opaque("命令里嵌套了另一条命令");
        if (x === "$") { const keep = masked; dollar(true); masked = keep; continue; }
        c.v += x; i++;
      }
      masked += '"'; continue;
    }
    if (ch === (ps ? "`" : "\\")) {
      const nx = src[i + 1] ?? "";
      if (nx === "\n" || nx === "\r") { i += nx === "\r" && src[i + 2] === "\n" ? 3 : 2; continue; } // 续行
      cur().v += nx; masked += nx; i += 2; continue;
    }
    if (!ps && ch === "`") throw new Opaque("命令里嵌套了另一条命令");
    if (ch === "$") { dollar(false); continue; }
    if (ps && ch === "@" && !w && /[{(]/.test(src[i + 1] ?? "")) {
      op(src[i + 1] === "{" ? "@{" : "("); nest.push(src[i + 1] === "{" ? "hash" : "paren"); masked += src.slice(i, i + 2); i += 2; continue;
    }
    if (ps && ch === "@" && !w && /\w/.test(src[i + 1] ?? "")) { cur().vars = true; cur().v += VAR; masked += ch; i++; continue; } // 展开传参
    if (ps && ch === ",") { end(); masked += ch; i++; continue; } // 数组：每一项单独检查
    if (ch === "(" || (ps && ch === "{")) { op(ch); nest.push(ch); masked += ch; i++; continue; }
    if (ch === ")" || (ps && ch === "}")) { op(ch); nest.pop(); masked += ch; i++; continue; }
    if (ch === "|" || ch === "&" || ch === ";") {
      const two = src.slice(i, i + 2);
      if (!ps && two === "&>") { op(">"); i += src[i + 2] === ">" ? 3 : 2; continue; }
      if (two === "&&" || two === "||") { op(";"); masked += two; i += 2; continue; }
      if (!ps && two === "|&") { op("|"); i += 2; continue; }
      if (ps && ch === "&") { op("&"); masked += ch; i++; continue; }
      op(ch === "|" ? "|" : ";"); masked += ch; i++; continue;
    }
    if (ch === ">" || ch === "<") {
      if (w && /^(\d|\*)$/.test((w as Word).v)) w = null;
      const m = /^(>>?\|?|<<?<?)(&\d|&-|\()?/.exec(src.slice(i, i + 5))!;
      if (m[2] === "(") throw new Opaque("使用了进程替换");
      if (m[1] === "<<") throw new Opaque("使用了内嵌文档");
      masked += m[0]; i += m[0].length;
      if (m[2]) { end(); continue; } // 2>&1
      if (m[1] === "<<<") { end(); continue; }
      op(ch); continue;
    }
    // PowerShell 的赋值与哈希表：把等号单独拆出来
    if (ps) {
      const asg = /^[+\-*/]?=(?!=)/.exec(src.slice(i, i + 3));
      const c = w as Word | null;
      if (asg && ((c && !c.quoted && c.startVar && c.v.startsWith(VAR)) || nest[nest.length - 1] === "hash" || !c)) {
        end(); toks.push(word("=")); masked += asg[0]; i += asg[0].length; continue;
      }
    }
    cur().v += ch; masked += ch; i++;
  }
  end();
  return { toks, masked, subs };
}

// ---------- 命令表 ----------

const set = (s: string) => new Set(s.trim().split(/\s+/));

/** 只读，不会改动文件 */
const READ = set(`ls dir cat type head tail wc cut tr grep egrep fgrep rg findstr stat file du df pwd true false test [ [[ which where whoami uname hostname date sleep
  basename dirname realpath readlink diff cmp comm nl tac seq jq column md5sum sha1sum sha256sum shasum exit return break continue wait set more less
  get-childitem gci get-content gc select-string sls get-item gi test-path resolve-path rvpa measure-object measure select-object select where-object ? sort-object group-object group
  format-table ft format-list fl format-wide fw out-string out-host oh out-null convertfrom-json convertto-json convertfrom-csv convertto-csv get-date get-location gl get-command gcm get-process ps gps
  get-service gsv compare-object compare split-path join-path get-filehash get-itemproperty gp get-itempropertyvalue gpv get-member gm start-sleep clear-host cls clear get-host get-help get-variable gv
  get-random get-unique gu get-culture set-strictmode get-psdrive test-connection`);
/** 读文件内容或目录的命令：位置要运行时才知道时也要问 */
const FILE_READ = set("ls dir cat type head tail more less nl tac get-content gc get-childitem gci select-string sls get-item gi grep egrep fgrep rg findstr");
const ECHO = set("echo printf write-output write write-host write-error write-warning write-verbose write-information write-debug");
/** 会写文件：每个路径都必须确定在授权目录内 */
const WRITE = set(`cp mv mkdir touch tee ln chmod patch sort uniq tree gzip gunzip zip unzip tar
  new-item ni md set-content sc add-content ac out-file tee-object copy-item copy cpi move-item move mi rename-item ren rni rename-itemproperty expand-archive compress-archive export-csv epcsv export-clixml`);
/** 开发工具：运行项目自己的代码，参数里的路径同样要在授权目录内 */
const TOOLS = set(`npm npx pnpm pnpx yarn bun bunx node deno tsc tsx vite vitest jest mocha playwright eslint prettier biome turbo webpack rollup esbuild next
  python python3 py pip pip3 uv poetry pytest ruff black mypy isort flake8 pyright go gofmt cargo rustc rustfmt java javac kotlinc mvn mvnw gradle gradlew dotnet msbuild
  make cmake ctest ninja gcc g++ clang clang++ cc swift swiftc ruby bundle rake rspec php composer phpunit perl lua luac`);
const INTERPRETERS = set("node bun deno tsx python python3 py ruby php perl lua");
/** 解释器里确定不带参数、也不会执行别处代码的选项；其余写法要问 */
const PLAIN_FLAG = /^(-[uBOsSv]+|--(inspect|test|watch|no-warnings|experimental-strip-types|experimental-transform-types|enable-source-maps|expose-gc|trace-warnings|trace-deprecation)|--(inspect|inspect-brk|max-old-space-size|disable-warning|test-[\w-]+|stack-size)=.*)$/;
const PY_MODULES = set("pip pytest unittest venv build mypy black ruff isort flake8 json.tool compileall py_compile coverage");

/** 删除、清空、提权、改系统：任何档位都要问 */
const DESTRUCTIVE = set(`rm rmdir rd del erase unlink shred srm truncate rimraf del-cli shx trash trash-put ri clc cli clp rp clear-content clear-item clear-itemproperty clear-recyclebin clear-disk initialize-disk format format-volume diskpart diskutil
  dd wipefs fdisk parted stop-computer restart-computer shutdown reboot halt poweroff sudo su doas runas chown chgrp icacls cacls takeown set-acl reg regedit bcdedit set-executionpolicy cipher vssadmin wbadmin
  schtasks sc.exe crontab launchctl systemctl killall set-itemproperty sp`);
/** 实际执行的内容写在字符串里、或由别处决定：任何档位都要问 */
const OPAQUE = set(`iex invoke-expression icm invoke-command invoke-item ii invoke-wmimethod invoke-cimmethod new-object add-type start-process saps start start-job sajb start-threadjob powershell pwsh cmd wsl
  mshta wscript cscript rundll32 regsvr32 osascript eval exec-inline xargs parallel ssh set-alias sal new-alias nal alias import-module ipmo set-variable sv set-item si invoke-webrequest iwr invoke-restmethod irm
  curl wget new-psdrive ndr mount subst bitsadmin certutil start-bitstransfer case function filter`);
const SHELLS = set("bash sh zsh dash ksh fish");

const PS_KEYWORDS = set("if else elseif foreach for while do until switch try catch finally return throw param begin process end in trap");
const SH_KEYWORDS = set("if then elif else fi while until do done ! { } time");
const SH_PREFIX = set("command builtin nohup env exec nice timeout stdbuf");

const PS_TYPES = set(`math datetime datetimeoffset string int int32 int64 long double decimal float bool char byte guid timespan version convert regex uri bitconverter array console
  io.path text.encoding text.regularexpressions.regex text.json.jsonserializer globalization.cultureinfo net.webutility`);
const PS_METHODS = set(`tostring split trim trimstart trimend replace substring startswith endswith contains containskey tolower toupper tolowerinvariant toupperinvariant indexof lastindexof padleft padright insert equals compareto
  gettype add addrange join format match matches ismatch getenumerator toarray count sum min max adddays addhours addminutes addseconds addmonths addyears subtract tolocaltime touniversaltime getvalue
  reverse sort first last where foreach getbytes getstring getfilename getextension getdirectoryname combine parse tryparse round floor ceiling abs keys values item clone push pop peek enqueue dequeue sin cos sqrt pow`);

// ---------- 判断 ----------

/** 返回需要询问用户的原因；null 表示可以直接执行。 */
export function commandRisk(cmd: string, ctx: CommandContext): CommandRisk | null {
  try {
    return new Checker(cmd, ctx).run();
  } catch (e) {
    return { kind: "opaque", detail: e instanceof Opaque ? e.message : "命令无法识别" };
  }
}

class Checker {
  private found: CommandRisk[] = [];
  private cwds: string[];
  private ps: boolean;
  private cmd: string;
  private ctx: CommandContext;
  private depth: number;
  constructor(cmd: string, ctx: CommandContext, cwds?: string[], depth = 0) {
    if (depth > 8) throw new Opaque("命令嵌套过深");
    this.cmd = cmd; this.ctx = ctx; this.depth = depth;
    this.ps = ctx.shell === "powershell";
    this.cwds = cwds ?? [path.resolve(ctx.cwd)];
  }

  run(): CommandRisk | null {
    const { toks, masked, subs } = tokenize(this.cmd, this.ps, this.cwds[0]);
    if (this.ps) this.checkDotNet(masked);
    const end = this.statements(toks, 0, "");
    if (end !== toks.length) throw new Opaque("括号不匹配");
    for (const s of subs) { const risk = new Checker(s, this.ctx, [...this.cwds], this.depth + 1).run(); if (risk) this.found.push(risk); }
    const secret = /\.ssh\b|\/etc\/shadow|\bKeychains\b/i.exec(this.cmd);
    if (secret) this.add("sensitive", secret[0]);
    const order: RiskKind[] = ["destructive", "sensitive", "opaque", "outside", "unknown"];
    const list = this.found.filter(r => !this.ctx.turbo || (r.kind !== "outside" && r.kind !== "unknown"));
    list.sort((a, b) => order.indexOf(a.kind) - order.indexOf(b.kind));
    return list[0] ?? null;
  }

  private add(kind: RiskKind, detail: string) { this.found.push({ kind, detail: detail.replaceAll(VAR, "…").slice(0, 200) }); }

  /** PowerShell 可以不用命令、直接调用 .NET 方法改文件：只放行确定无害的类型与方法。 */
  private checkDotNet(src: string) {
    for (const m of src.matchAll(/\[\s*([\w.]+)[^\]]*\]\s*::\s*(\w*)/g)) {
      const type = m[1].toLowerCase().replace(/^system\./, ""), member = m[2].toLowerCase();
      if (PS_TYPES.has(type)) continue;
      if (type === "io.file" && /^(readall\w*|readlines|exists|get\w+)$/.test(member)) continue;
      if (type === "io.directory" && /^(exists|get\w+|enumerate\w+)$/.test(member)) continue;
      if (type === "environment" && /^(newline|machinename|username|processorcount|osversion|version|getfolderpath|currentdirectory|tickcount\w*)$/.test(member)) continue;
      this.add(/delete|truncate/.test(member) ? "destructive" : "opaque", `[${m[1]}]::${m[2]}`);
    }
    // 变量或嵌套类型上的静态方法、把字符串转换成会打开文件的类型
    if (/(\$[\w:]+|\))\s*::/.test(src) || /\]\s*\]\s*::\s*(?!new\b)/i.test(src) || /\[\s*(?:system\.)?(io|net|diagnostics|management|reflection|scriptblock|wmi\w*|adsi\w*|activator)\b[\w.]*\s*\](?!\s*::)/i.test(src)) this.add("opaque", "间接使用了 .NET 类型");
    if (/\.\s*foreach\s*\(\s*[^{\s]/i.test(src)) this.add("opaque", ".ForEach()");
    if (/::\s*["'$(]/.test(src) || /(\$[\w:]+|[)\]}])\.\s*["'$(]/.test(src)) this.add("opaque", "方法名由运行时决定");
    for (const m of src.matchAll(/(?<!:)(?:[\w)\]}"'])\.\s*([A-Za-z_]\w*)\s*\(/g)) {
      const name = m[1].toLowerCase();
      if (!PS_METHODS.has(name)) this.add(/^(delete|kill|clear|moveto)$/.test(name) ? "destructive" : "opaque", `.${m[1]}()`);
    }
  }

  /** 从 i 开始解析到 closer，逐条检查；返回结束位置。 */
  private statements(toks: Tok[], i: number, closer: string, hash = false): number {
    let words: Word[] = [];
    const finish = (piped: boolean) => {
      let ws = words;
      words = [];
      if (hash) { const eq = ws.findIndex(x => x.v === "=" && !x.quoted); if (eq >= 0) ws = ws.slice(eq + 1); }
      this.statement(ws, piped);
    };
    const inner: Word = { t: "word", v: VAR, quoted: false, vars: true, startVar: "", sub: true };
    for (; i < toks.length; i++) {
      const k = toks[i];
      if (k.t === "word") { words.push(k); continue; }
      if (k.v === closer) { finish(false); return i; }
      switch (k.v) {
        case ";": finish(false); break;
        case "|": finish(true); break;
        case "(": i = this.group(toks, i, ")"); words.push({ ...inner }); break;
        case "{": i = this.group(toks, i, "}"); words.push({ ...inner, block: true }); break;
        case "@{": i = this.group(toks, i, "}", true); words.push({ ...inner }); break;
        case "&": finish(false); words.push(word("&")); break; // 前面的转入后台，后面是新命令
        case ">": case "<": {
          const next = toks[i + 1];
          if (!next || next.t !== "word") throw new Opaque("重定向的目标由运行时决定");
          i++;
          if (/^(\/dev\/(null|stdout|stderr)|nul)$/i.test(next.v) || (this.ps && next.startVar.toLowerCase() === "null")) break;
          this.path(next, k.v === ">");
          break;
        }
        default: throw new Opaque("括号不匹配");
      }
    }
    if (closer) throw new Opaque("括号不匹配");
    finish(false);
    return i;
  }

  private group(toks: Tok[], i: number, closer: string, hash = false): number { return this.statements(toks, i + 1, closer, hash); }

  private statement(ws: Word[], piped: boolean): void {
    if (ws.length === 0) return;
    const head = ws[0], low = head.v.toLowerCase();
    if (this.ps) {
      if (!head.quoted && !head.vars && PS_KEYWORDS.has(low) && !(low === "foreach" && !ws[1]?.sub)) {
        // 关键字后的括号与脚本块已逐条检查；块后面可以直接跟下一条语句
        const block = ws.findIndex(x => x.block);
        const rest = ws.slice(block >= 0 ? block + 1 : 1);
        if (block >= 0) this.paths(ws.slice(1, block), false);
        return this.statement(rest, piped);
      }
      if (head.block) return this.statement(ws.slice(1), piped);
      if (!head.quoted && (low === "&" || low === ".")) {
        if (ws.length === 1) return;
        if (ws[1].vars) return this.add("opaque", "要执行的命令由运行时决定");
        return this.command(ws.slice(1), piped);
      }
      const eq = ws.findIndex(x => x.v === "=" && !x.quoted);
      if (eq > 0 && head.startVar) {
        const v = head.startVar.toLowerCase();
        if (v.startsWith("env:") ? !/^env:(node_env|ci|debug|no_color|force_color|lang|lc_all|tz)$/.test(v) : /^(function|alias|psdefaultparametervalues|profile)\b/.test(v)) this.add("unknown", `$${head.startVar} =`);
        return this.statement(ws.slice(eq + 1), piped);
      }
      // 表达式：变量、字符串、数字、类型、运算符开头
      if (head.sub || head.quoted || head.startVar || head.vars || /^(\[|-|!|,|=|[\d.]+$|\d+\.\.)/.test(head.v) || /^\.[A-Za-z]\w*$/.test(head.v)) return this.paths(ws, false);
      return this.command(ws, piped);
    }
    if (!head.quoted && SH_KEYWORDS.has(low)) return this.statement(ws.slice(1), piped);
    if (!head.quoted && (low === "for" || low === "select")) return this.paths(ws.slice(1), false);
    const asg = /^([A-Za-z_]\w*)\+?=/.exec(head.v);
    if (asg && !head.sub) {
      if (!/^(NODE_ENV|CI|DEBUG|NO_COLOR|FORCE_COLOR|LANG|LC_ALL|TZ)$/.test(asg[1]) && ws.length > 1) this.add("unknown", asg[1] + "=");
      this.path({ ...head, v: head.v.slice(asg[0].length) }, false);
      return this.statement(ws.slice(1), piped);
    }
    if (head.sub) return this.statement(ws.slice(1), piped);
    if (ws[1]?.sub) return this.add("opaque", head.v + "()"); // 定义函数
    if (!head.quoted && SH_PREFIX.has(low)) {
      if (low === "command" && /^-[vV]$/.test(ws[1]?.v ?? "")) return;
      let j = 1;
      while (j < ws.length && (ws[j].v.startsWith("-") || /^\d+[smhd]?$/.test(ws[j].v))) j++;
      if (low === "env" && ws.slice(1, j).some(x => /^(-S|--split)/.test(x.v))) this.add("opaque", "env -S");
      return this.statement(ws.slice(j), piped);
    }
    return this.command(ws, piped);
  }

  private command(ws: Word[], piped: boolean): void {
    const head = ws[0], args = ws.slice(1);
    if (head.vars || (!this.ps && /[*?{]/.test(head.v) && !["?", "{", "}"].includes(head.v))) return this.add("opaque", "要执行的命令由运行时决定");
    let name = head.v.toLowerCase();
    const isPath = /[\\/]/.test(name) && !name.startsWith("microsoft.powershell.");
    if (/[\\/]/.test(name)) name = name.split(/[\\/]/).pop()!;
    if (name !== "sc.exe") name = name.replace(/\.(exe|cmd|bat|com|ps1)$/, "");
    const a = args.map(x => x.v), has = (re: RegExp) => a.some(x => re.test(x));

    if (DESTRUCTIVE.has(name) || /^(remove|uninstall|disable|stop|reset|dismount)-/.test(name) || name.startsWith("mkfs")) return this.add("destructive", head.v);
    if (OPAQUE.has(name)) return this.add("opaque", head.v);
    // 写明了位置的程序：除系统自带的以外，程序本身也要在授权目录内
    if (isPath && !/^(\/usr(\/local)?|\/opt\/homebrew)?\/s?bin\/[^/]+$/.test(head.v)) this.path(head, true);
    if (name === "trap" || name === "export" || name === "declare" || name === "unset" || name === "source" || name === ".") {
      if (name === "source" || name === ".") return this.localScript(args[0], args.slice(1));
      if (name === "trap" || has(/^(PATH|LD_|DYLD_|NODE_OPTIONS|PYTHON|GIT_|BASH_ENV|ENV|PROMPT_COMMAND)/)) return this.add("opaque", head.v);
      return this.paths(args, false);
    }
    if (SHELLS.has(name)) {
      let j = 0;
      while (j < args.length && /^-[eux]+$/.test(a[j])) j++;
      if (j >= args.length || a[j].startsWith("-")) return this.add("opaque", head.v);
      return this.localScript(args[j], args.slice(j + 1));
    }
    if (["cd", "chdir", "sl", "set-location", "pushd", "push-location", "popd", "pop-location"].includes(name)) return this.chdir(args, head.v);
    if (ECHO.has(name)) { if (piped) this.paths(args, false); return; }
    if (name === "git") return this.git(args);
    if (name === "find") {
      if (has(/^-(delete|exec|execdir|ok|okdir|fprint\w*|fls)$/)) return this.add(has(/^-delete$/) ? "destructive" : "opaque", "find " + a.find(x => /^-(delete|exec|ok|f)/.test(x)));
      return this.paths(args, false);
    }
    if (["foreach-object", "%", "foreach"].includes(name)) {
      if (args.some(x => !x.block && !x.v.startsWith("-"))) return this.add("opaque", head.v); // 直接写成员名：对每个对象调用该方法
      return;
    }
    if (name === "sed") {
      if (a.filter(x => x === "-e").length > 1) return this.add("opaque", "sed");
      const plain = args.filter(x => !/^-(n|E|r|e|i|s)$|^-i\.\w+$/.test(x.v));
      const script = plain[0]?.v ?? "";
      if (has(/^(-f|--)/) || !/^(\d+|\$)?(,(\d+|\$))?[pdq]$|^(\d+|\$)?(,(\d+|\$))?s([^\w\s])(?:(?!\7).)*\7(?:(?!\7).)*\7[gIip\d]*$/.test(script)) return this.add("opaque", "sed " + script);
      return this.paths(plain.slice(1), has(/^-i/));
    }
    if (name === "awk" || name === "gawk") {
      if (has(/system|getline|[>|]|^-[fi]|^--/)) return this.add("opaque", head.v);
      return this.paths(args, false);
    }
    if (name === "rsync" || name === "robocopy") {
      if (has(/^--(delete|remove)|^\/(mir|purge|move?)$/i)) return this.add("destructive", head.v);
      return this.add("unknown", head.v);
    }
    if (READ.has(name)) {
      if (name === "rg" && has(/^--(pre|hostname-bin)/)) return this.add("opaque", "rg --pre");
      if (FILE_READ.has(name)) for (const x of args) if (!x.block && (x.sub || (x.vars && x.v.startsWith(VAR)))) this.add("outside", `${head.v} ${x.v}`);
      return this.paths(args, false);
    }
    if (WRITE.has(name)) {
      if (name === "tar" && has(/^(-\w*[IF]|--(to|che|use|rsh|info|new-v))/)) return this.add("opaque", "tar");
      if (name === "tar" && has(/^--(remo|recursive-u)/)) return this.add("destructive", "tar --remove-files");
      if (name === "zip" && has(/^(-\w*m|--mo)/)) return this.add("destructive", "zip -m");
      if ((name === "zip" && has(/^(-\w*T|--(te|unz))/)) || (name === "sort" && has(/^--comp/))) return this.add("opaque", head.v);
      if (name === "chmod" && has(/^-\w*R/)) return this.add("destructive", "chmod -R");
      return this.paths(args.filter((_, j) => !(this.ps && /^-(value|inputobject|encoding)$/i.test(a[j - 1] ?? ""))), true);
    }
    if (TOOLS.has(name)) return this.tool(name, head.v, args);
    if (isPath) return this.localScript(head, args);
    // 不认识的程序：参数里带着删除类动作（docker rm、kubectl delete、某个前缀程序 + rm）时按删除处理
    const bare = a.map(x => x.toLowerCase().split(/[\\/]/).pop()!.replace(/\.(exe|cmd)$/, ""));
    if (bare.some(x => DESTRUCTIVE.has(x) || /^(delete|destroy|remove|purge|prune|drop|uninstall|wipe|reset)$/.test(x)) || /\b(drop\s+(table|database|schema)|truncate\s+table|delete\s+from)\b/i.test(a.join(" "))) return this.add("destructive", head.v + " " + (a[0] ?? ""));
    if (bare.some(x => SHELLS.has(x) || x === "powershell" || x === "pwsh" || x === "cmd")) return this.add("opaque", head.v + " " + (a[0] ?? ""));
    this.paths(args, false);
    this.add("unknown", head.v);
  }

  private localScript(file: Word | undefined, args: Word[]) {
    if (!file || file.vars) return this.add("opaque", "要执行的脚本由运行时决定");
    const before = this.found.length;
    this.path(file, true);
    if (this.found.length === before) this.paths(args, true);
  }

  private tool(name: string, shown: string, args: Word[]): void {
    const a = args.map(x => x.v), has = (re: RegExp) => a.some(x => re.test(x));
    const sub = a.find(x => !x.startsWith("-")) ?? "";
    // 替别的程序跑腿的命令：看它真正要运行的是什么
    const via = /^(npx|pnpx|bunx)$/.test(name) ? 0 : (name === "npm" && /^(exec|x)$/.test(sub)) || (/^(pnpm|yarn)$/.test(name) && /^(exec|dlx)$/.test(sub)) || (name === "bun" && sub === "x") || (/^(uv|poetry)$/.test(name) && sub === "run") || (name === "bundle" && sub === "exec") ? a.indexOf(sub) + 1 : -1;
    if (via >= 0) {
      let j = via;
      while (j < a.length && /^(--|-y|--yes|--no|--no-install|--offline)$/.test(a[j])) j++;
      if (j >= a.length) return;
      if (a[j].startsWith("-")) return this.add("opaque", shown + " " + a[j]);
      const inner = a[j].toLowerCase();
      if (!TOOLS.has(inner) && !DESTRUCTIVE.has(inner)) return this.add("unknown", shown + " " + a[j]); // 可能会下载并运行任意程序包
      return this.command(args.slice(j), false);
    }
    if (/^(npm|pnpm|yarn|bun)$/.test(name) && a.some(x => /^(rimraf|del|del-cli|shx|trash|rm)$/.test(x)) && !/^(add|install|i|remove|uninstall)$/.test(sub)) return this.add("destructive", shown + " " + a.join(" "));
    if ((name === "bun" || name === "deno") && (has(/^https?:/) || (sub && !/^(run|test|install|i|add|remove|build|fmt|lint|check|cache)$/.test(sub) && !/\.\w+$/.test(sub)))) return this.add("opaque", shown + " " + sub);
    if (INTERPRETERS.has(name) && !(["bun", "deno"].includes(name) && a[0] === sub && !/\.\w+$/.test(sub))) {
      if (a.length === 1 && /^(--version|-V|--help|-v|-h)$/.test(a[0])) return;
      const at = a.findIndex(x => !x.startsWith("-"));
      const flags = at < 0 ? a : a.slice(0, at);
      if (name.startsWith("py")) {
        const m = a.indexOf("-m");
        if (m >= 0 && m < at && a.slice(0, m).every(x => PLAIN_FLAG.test(x))) {
          if (!PY_MODULES.has(a[m + 1] ?? "")) return this.add("opaque", `${shown} -m ${a[m + 1] ?? ""}`);
          return this.paths(args.slice(m + 2), true);
        }
      }
      if (flags.some(x => !PLAIN_FLAG.test(x)) || (at < 0 && !a.includes("--test"))) return this.add("opaque", shown + (flags[0] ? " " + flags[0] : ""));
    }
    if (/^(npm|pnpm|yarn|npx|pnpx|bun|bunx)$/.test(name)) {
      if (has(/^(-c|--call|--shell-mode)$/)) return this.add("opaque", shown + " -c");
      if (has(/^(-g|--global)$/) || /^(publish|unpublish|login|logout|adduser|token|owner|access|deprecate|dist-tag|config|set|link|unlink|global|store)$/.test(sub)) this.add("unknown", `${shown} ${sub}`);
    }
    if (name === "go" && (has(/^--?(toolexec|exec|vettool|overlay)\b/) || (sub === "env" && has(/^-w$/)) || sub === "clean")) this.add("opaque", "go " + sub);
    if ((name === "make" && (has(/^(--ev|-\w*E)/) || a.some((x, k) => /^-\w*f$/.test(x) && a[k + 1] === "-"))) || (name === "cmake" && has(/^-E$/)) || (name === "cargo" && has(/^--config/))) return this.add("opaque", shown + " " + (a[0] ?? ""));
    if (/^(cargo|dotnet|composer|poetry|uv|mvn|mvnw)$/.test(name) && has(/^(publish|login|push|deploy|global|config)$/)) this.add("unknown", `${shown} ${sub}`);
    this.paths(args, true);
  }

  private git(args: Word[]) {
    let j = 0;
    while (j < args.length && args[j].v.startsWith("-")) {
      const v = args[j].v;
      if (v === "-C") { if (args[j + 1]) this.path(args[j + 1], true); j += 2; continue; }
      if (/^(--no-pager|--version|--help|-P|-p|--paginate)$/.test(v)) { j++; continue; }
      return this.add("opaque", "git " + v);
    }
    const sub = args[j]?.v ?? "", rest = args.slice(j + 1), a = rest.map(x => x.v);
    if (args[j]?.vars) return this.add("opaque", "git …");
    const has = (re: RegExp) => a.some(x => re.test(x));
    const bad = () => this.add("destructive", `git ${sub} ${a[0] ?? ""}`.trim());
    // git 接受选项的缩写（--har = --hard），下面都按前缀判断
    if (has(/^--(upl|rece|ex|open|config)|^-O|^ext::/) || (sub === "clone" && has(/^-c/))) return this.add("opaque", "git " + sub);
    switch (sub) {
      case "": case "status": case "log": case "diff": case "show": case "rev-parse": case "describe": case "blame": case "ls-files": case "ls-tree": case "ls-remote": case "grep": case "shortlog":
      case "cat-file": case "merge-base": case "reflog": case "version": case "help": case "rev-list": case "name-rev": case "whatchanged":
        if (sub === "reflog" && has(/^(expire|delete)$/)) return bad();
        return this.paths(rest, has(/^--output/));
      case "rm": case "clean": case "filter-branch": case "filter-repo": case "prune": case "gc": case "update-ref": return bad();
      case "branch": case "tag": if (has(/^(-[a-zA-Z]*[dDfMC]|--(d|forc|mov).*)$/)) return bad(); break;
      case "reset": if (has(/^--(h|m|k)/)) return bad(); break;
      case "restore": if (!has(/^(--st\w*|-S)$/) || has(/^(--w|-\w*W)/)) return bad(); break;
      case "checkout":
        if (has(/^(--|-\w*[fBp]\w*|--(forc|ou|th|pa|me|con).*|\.)$/) || rest.some(x => !x.v.startsWith("-") && (/[*?]/.test(x.v) || this.cwds.some(c => fs.existsSync(path.resolve(c, x.v)))))) return bad(); // 会丢弃未提交的修改
        break;
      case "switch": if (has(/^(-\w*[fC]|--(forc|di))/)) return bad(); break;
      case "stash": if (has(/^(drop|clear)$/)) return bad(); break;
      case "push": if (has(/^(-\w*[fd]\w*|--(forc|d|mi|pru).*)$|^[+:]/)) return bad(); break;
      case "worktree": if (has(/^(remove|prune)$/)) return bad(); break;
      case "remote": if (a.length && !/^(-v|show|get-url)$/.test(a[0])) return this.add("unknown", "git remote " + a[0]); break;
      case "config": if (!has(/^(--get\S*|-l|--list)$/)) return this.add("opaque", "git config"); break; // 配置里可以写要执行的命令
      case "add": case "commit": case "fetch": case "pull": case "clone": case "init": case "merge": case "rebase": case "cherry-pick": case "revert": case "apply": case "am": case "mv":
        if (sub === "rebase" && has(/^-\w*x/)) return this.add("opaque", "git rebase --exec");
        break;
      default: return this.add("unknown", "git " + sub);
    }
    // 提交说明不是路径
    this.paths(rest.filter((_, k) => !/^(-m|--message|-[a-z]*m)$/.test(a[k - 1] ?? "") && !/^--message=/.test(a[k])), true);
  }

  private chdir(args: Word[], shown: string) {
    const target = args.find(x => !x.v.startsWith("-") || x.v === "-");
    if (!target || target.vars || target.v === "-") return this.add("opaque", shown);
    this.path(target, true);
    for (const c of [...this.cwds]) this.cwds.push(path.resolve(c, home(target.v)));
    if (this.cwds.length > 64) throw new Opaque("切换目录过多");
  }

  private paths(ws: Word[], write: boolean) {
    for (const w of ws) {
      if (!w.sub) this.path(w, write);
      else if (write && !w.block) this.add("opaque", "目标由运行时决定");
    }
  }

  /** 检查一个参数可能指向的位置。write：会写入，因此不确定的内容也要问。 */
  private path(w: Word, write: boolean) {
    if (w.vars && write) this.add("opaque", w.v);
    let v = w.v;
    if (v.startsWith("-")) {
      const m = /^-[^=:]*[=:](.*)$/s.exec(v) ?? /^-\w([\\/.~].*|[A-Za-z]:.*)$/s.exec(v);
      if (!m) return;
      v = m[1];
    } else if (isWin && /^\/[A-Za-z]\w*([:=].*)?$/.test(v)) { // Windows 程序的 /开关
      if (!write || /[:=]/.test(v)) v = v.replace(/^\/\w+[:=]?/, "");
    }
    const parts = [v];
    const eq = /^[\w.-]+=(.*)$/s.exec(v);
    if (eq) parts.push(eq[1]);
    if (!this.ps && !w.quoted && /\{[^}]*(,|\.\.)[^}]*\}/.test(v)) this.add(write ? "opaque" : "outside", v);
    for (const p of parts) this.onePath(p.trim(), write);
  }

  private onePath(p: string, write: boolean) {
    if (!p || p.length > 1000 || p.includes("\n") || p === VAR) return;
    if (/^(https?|git|ssh|wss?):\/\//i.test(p) || /^git@[\w.-]+:/.test(p)) return;
    if (/^file:/i.test(p)) return this.add("outside", p);
    // 网络路径与 \\?\ 设备路径：先判断再说，不去访问（访问网络路径会把本机凭据发给对方）
    if (isWin && /^[\\/]{2}/.test(p)) { if (write || /^[\\/]{2}[^\\/]+[\\/][^\\/]/.test(p)) this.add("outside", p); return; }
    // 注册表、证书等 PowerShell 驱动器，以及自定义驱动器
    if (this.ps && (/^[\w.\\]+::/.test(p) && /^(microsoft\.|filesystem|registry)/i.test(p) || /^\w{2,}:([\\/](?!\/)|$)/.test(p) || /^(hk\w+|env|cert|wsman|variable|function|alias):/i.test(p))) return this.add("outside", p);
    if (/^~[^\\/]/.test(p)) { if (!this.ps) this.add("outside", p); return; }
    p = home(p);
    if (isWin && !this.ps) p = p.replace(/^\/([A-Za-z])(?=\/|$)/, "$1:/");
    const lit = p.split(VAR)[0];
    const glob = /[*?[]/.exec(lit);
    const base = p.includes(VAR) ? lit.replace(/[^\\/]*$/, "") : glob ? lit.slice(0, glob.index).replace(/[^\\/]*$/, "") : lit;
    const tail = p.slice(base.length); // 通配符 / 变量之后仍可能有 ..
    if (/(^|[\\/])\.\.([\\/]|$)/.test(tail)) return this.add("outside", p);
    if (!base && p.includes(VAR)) return;
    for (const c of this.cwds) {
      const abs = path.resolve(c, base || ".");
      if (!write && !fs.existsSync(abs)) continue; // 只读命令：不存在就不是路径（正则、网址片段等）
      const why = this.ctx.riskyPath?.(abs) ?? this.ctx.riskyPath?.(realPathOf(abs));
      if (why) { this.add("sensitive", why); return; }
      if (this.ctx.roots.length && !reallyInside(this.ctx.roots, abs)) { this.add("outside", p); return; }
    }
  }
}

function home(p: string): string {
  if (p === "~") return os.homedir();
  return /^~[\\/]/.test(p) ? path.join(os.homedir(), p.slice(2)) : p;
}
