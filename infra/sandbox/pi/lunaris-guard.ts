// lunaris-guard：Lunaris 随包附带的 Pi 扩展，把 Code 会话的权限档（ask / auto / turbo / plan）落到 Pi 的工具调用上。
// 云端沙箱镜像与 Windows / macOS 桌面端共用这一份（桌面端打包进 resources/agent/）。
//
// 约定（与后端 pi_engine.go / 桌面端主进程对齐）：
//   - 环境变量 LUNARIS_PERMISSION = ask | auto | turbo | plan（缺省 ask）；LUNARIS_ROOT = 允许读写的根目录（缺省为进程工作目录）。
//   - ask 档：bash / write / edit / powershell 每次调用前 ctx.ui.confirm(title, message)，
//     title = 工具名，message = 参数 JSON。RPC 模式下它以 extension_ui_request{method:"confirm"} 转给宿主，
//     宿主映射成 Lunaris 的 tool.confirm，用户回答后回 extension_ui_response{confirmed}；拒绝时返回 block + 原因，Pi 把原因交给模型继续对话。
//   - auto 档：只有看得懂、确定不删除内容且只涉及工作目录的命令才自动放行，其余先确认（规则见 command-safety.ts，与桌面端内置引擎共用）。
//   - turbo 档：可以访问其它目录、运行任意程序；删除、看不出会做什么的命令，以及涉及系统目录或敏感凭据时仍要确认。
//   - plan 档：写类工具一律拦截（后端另外用 --tools read,grep,find,ls 只开只读工具，双保险）。
//   - 所有档位：灾难性破坏命令（rm -rf /、mkfs、写块设备、fork 炸弹等）一律直接拦截。

import * as os from "node:os";
import * as path from "node:path";
import { fileURLToPath } from "node:url";
import { commandRisk, reallyInside, realPathOf, type RiskKind } from "./command-safety.ts";

type ToolCallEvent = { toolName: string; input?: Record<string, unknown> };
type Ctx = { ui: { confirm(title: string, message: string): Promise<boolean> } };
type Api = { on(event: "tool_call", fn: (e: ToolCallEvent, ctx: Ctx) => Promise<{ block: true; reason: string } | void>): void };

const WRITE_TOOLS = new Set(["bash", "write", "edit", "powershell"]);
const CATASTROPHIC = [
  /\brm\s+-[a-z]*r[a-z]*f?\s+\/(\s|$|\*)/i,
  /\bmkfs(\.|\s)/i,
  /\bdd\s+[^|]*of=\/dev\//i,
  /:\(\)\s*\{\s*:\|:&\s*\};:/,
  /\bdiskutil\s+erase/i,
  /\b(Format-Volume|Clear-Disk)\b/i,
];
const RISK_TEXT: Record<RiskKind, string> = {
  destructive: "会删除内容或修改系统",
  opaque: "执行前无法确定它会做什么",
  outside: "可能涉及工作目录以外的位置",
  sensitive: "涉及系统目录或敏感凭据",
  unknown: "运行了无法判断是否安全的程序",
};
const SENSITIVE_FILE_RE = /(?:^|[\\/])(id_rsa|id_ed25519|id_ecdsa|authorized_keys|known_hosts|shadow|master\.key|credentials|keychain|.*\.pem|.*\.p12|.*\.pfx|.*\.jks|.*\.keystore)$/i;

const isWin = process.platform === "win32";
const norm = (p: string) => (isWin ? p.toLowerCase() : p);

/** 与 Pi 解析路径的方式一致：开头的 @ 会被去掉，~ 会展开，file:// 会转成本机路径。 */
function expandHome(raw: string): string {
  let s = raw.trim().replace(/^@/, "");
  if (/^file:/i.test(s)) { try { s = fileURLToPath(s); } catch { /* 原样按文件名处理 */ } }
  if (s === "~") return os.homedir();
  if (s.startsWith("~/") || s.startsWith("~\\")) return path.join(os.homedir(), s.slice(2));
  return s;
}

/** 按真实位置判断：工作目录里指向外面的符号链接 / 联接点不算在目录内。 */
const inside = (root: string, p: string) => reallyInside([root], path.resolve(root, expandHome(p)));

function highRiskPathReason(root: string, raw: string): string | null {
  const abs = path.resolve(root, expandHome(raw));
  return riskyPath(abs) ?? riskyPath(realPathOf(abs));
}

function riskyPath(abs: string): string | null {
  const n = norm(abs).replace(/[\\/]+$/, "");
  const parsedRoot = norm(path.parse(abs).root).replace(/[\\/]+$/, "");
  if (n === parsedRoot) return "磁盘根目录属于高危路径";

  const home = os.homedir();
  const dirs: Array<[string, string]> = [
    [path.join(home, ".ssh"), "SSH 密钥目录 (~/.ssh) 属于敏感凭据路径"],
    [path.join(home, ".gnupg"), "GPG 密钥目录 (~/.gnupg) 属于敏感凭据路径"],
    [path.join(home, ".aws"), "AWS 凭据目录 (~/.aws) 属于敏感凭据路径"],
    [path.join(home, ".kube"), "Kubernetes 配置目录 (~/.kube) 属于敏感凭据路径"],
    [path.join(home, ".docker"), "Docker 凭据目录 (~/.docker) 属于敏感凭据路径"],
    [path.join(home, ".lunaris-signing"), "签名密钥目录属于敏感凭据路径"],
  ];
  if (isWin) {
    dirs.push(
      [process.env.SystemRoot || "C:\\Windows", "Windows 系统目录属于高危路径"],
      ["C:\\Program Files", "系统程序目录属于高危路径"],
      ["C:\\Program Files (x86)", "系统程序目录属于高危路径"],
      ["C:\\ProgramData", "系统数据目录属于高危路径"],
      [path.join(home, "AppData", "Local", "Microsoft", "Credentials"), "系统凭据目录属于敏感路径"],
      [path.join(home, "AppData", "Roaming", "Microsoft", "Protect"), "系统密钥目录属于敏感路径"],
    );
  } else {
    dirs.push(
      ["/System", "macOS 系统目录 (/System) 属于高危路径"],
      ["/Library", "系统级库目录 (/Library) 属于高危路径"],
      ["/usr", "系统程序目录 (/usr) 属于高危路径"],
      ["/bin", "系统二进制目录 (/bin) 属于高危路径"],
      ["/sbin", "系统管理二进制目录 (/sbin) 属于高危路径"],
      ["/etc", "系统配置目录 (/etc) 属于高危路径"],
      ["/private/etc", "系统配置目录 (/private/etc) 属于高危路径"],
      ["/var", "系统运行目录 (/var) 属于高危路径"],
      ["/private/var", "系统运行目录 (/private/var) 属于高危路径"],
      ["/dev", "设备目录 (/dev) 属于高危路径"],
      ["/proc", "内核进程目录 (/proc) 属于高危路径"],
      ["/sys", "内核系统目录 (/sys) 属于高危路径"],
      [path.join(home, "Library", "Keychains"), "系统钥匙串目录属于敏感凭据路径"],
    );
  }
  for (const [d, reason] of dirs) {
    const dn = norm(path.resolve(d)).replace(/[\\/]+$/, "");
    if (n === dn || n.startsWith(dn + path.sep)) return reason;
  }
  if (SENSITIVE_FILE_RE.test(abs)) return "该文件疑似密钥或系统敏感凭据";
  return null;
}

export default function lunarisGuard(pi: Api) {
  const mode = (process.env.LUNARIS_PERMISSION ?? "ask").toLowerCase();
  const root = process.env.LUNARIS_ROOT || process.cwd();

  pi.on("tool_call", async (event, ctx) => {
    const name = event.toolName;
    const input = event.input ?? {};
    let riskReason: string | null = null;
    for (const key of ["path", "file_path", "filePath", "cwd"]) {
      const v = input[key];
      if (typeof v === "string" && v !== "") {
        if (mode !== "turbo") {
          if (!inside(root, v)) {
            return { block: true, reason: `路径 ${v} 不在授权的工作目录内` };
          }
        } else {
          const r = highRiskPathReason(root, v);
          if (r) riskReason = r;
        }
      }
    }
    const cmd = typeof input.command === "string" ? input.command : "";
    if (cmd && CATASTROPHIC.some(re => re.test(cmd))) {
      return { block: true, reason: "危险命令已被拦截" };
    }
    if (mode === "plan" && WRITE_TOOLS.has(name)) {
      return { block: true, reason: "当前为计划模式：只输出计划，不执行修改或命令" };
    }
    if (cmd && !riskReason) {
      const risk = commandRisk(cmd, {
        shell: name === "powershell" ? "powershell" : "posix",
        roots: [root],
        cwd: typeof input.cwd === "string" && input.cwd ? path.resolve(root, expandHome(input.cwd)) : root,
        turbo: mode === "turbo",
        riskyPath,
      });
      if (risk) riskReason = `这条命令${RISK_TEXT[risk.kind]}（${risk.detail}）`;
    }
    if (riskReason) {
      const ok = await ctx.ui.confirm(name, JSON.stringify({ ...input, _riskReason: riskReason }));
      if (!ok) return { block: true, reason: `高危操作未获批准：${riskReason}` };
      return;
    }
    if (!WRITE_TOOLS.has(name)) return;
    if (mode === "ask") {
      const ok = await ctx.ui.confirm(name, JSON.stringify(input));
      if (!ok) return { block: true, reason: "用户拒绝了这次调用" };
    }
  });
}
