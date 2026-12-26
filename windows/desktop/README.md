# Lunaris 桌面端（Windows / macOS，Electron）

界面和网页端是同一份：仓库里的共用界面包 [`@lunaris/ui`](../../packages/ui)（聊天、Markdown、Artifacts、设置、账户、控制台）。这个目录只放 **桌面壳**：

| 路径 | 作用 |
| --- | --- |
| `electron/main.ts` | 主进程：窗口、令牌加密保存、API 转发、本地 Agent 编排 |
| `electron/api.ts` | 后端代理：界面的所有 `/api/v1` 请求经这里转发；**令牌只在这里保管并刷新**（系统凭据 DPAPI 加密），不受 CORS 限制，遵循系统代理 |
| `electron/agent/` | 本地 Agent：文件 / PowerShell / 打开网页工具、授权文件夹、允许·询问·禁止、stdio MCP（官方 TS SDK）、`/api/v1/ws` 连接（协议见 [`api/ws.md`](../../api/ws.md)） |
| `electron/preload.ts` | 向界面暴露的受限桥（`window.lunaris`） |
| `src/` | 桌面壳界面：窄标题栏（应用菜单 + 系统窗口按钮 + 本地 Agent 入口）、本地 Agent 面板、本机操作确认框 |

## 运行

先在**仓库根目录**装共用依赖（npm workspaces），再装本目录的：

```bash
npm install                 # 仓库根目录
cd windows/desktop
npm install
node node_modules/electron/install.js    # npm 11 默认不跑安装脚本，手动下载 Electron 二进制
node node_modules/esbuild/install.js
```

```bash
npm run build               # 构建界面（Vite）+ 主进程（esbuild）
npm start                   # 运行
npm test                    # 本地 Agent 的单元测试（路径越界、权限、diff、PowerShell、stdio MCP 往返）
npm run typecheck
```

服务器地址默认 `http://127.0.0.1:8080`，请改成你部署的地址（已保存过的地址继续有效）；要换，点左上角菜单 → 文件 → 服务器地址…（也可以用环境变量 `LUNARIS_SERVER` 临时指定）。

## 页面来源和请求怎么走

窗口加载的就是**服务器地址**（如 `https://ai.example.com/`），但主进程拦截了发往该地址的 http(s) 请求：`/api/v1/*` 交给后端代理，其余路径用本地打包好的界面文件回应。这样界面里的 `location.origin`（API Key 的 Base URL、邀请链接）、相对路径 `/api/v1` 都和网页版完全一致，也没有 CORS 问题。换服务器地址后应用会自动重启。主进程自己发往服务器的请求必须带 `bypassCustomProtocolHandlers`，否则会被拦回来死循环。

下载（导出数据、导出记忆、用量 CSV）直接存进「下载」文件夹，重名自动加序号，完成后弹通知。麦克风（听写）和剪贴板权限放行，摄像头、定位、通知等一律拒绝。

## 本地数据

`%APPDATA%\Lunaris`：`settings.json`（服务器地址、界面偏好）、`agent.json`（授权文件夹、工具权限、本地 MCP；MCP 环境变量用 DPAPI 加密）、`tokens/`（登录令牌，DPAPI 加密，每个服务器一份）。

## 本地 Agent 的安全约定

- 文件工具只能访问授权文件夹；路径经符号链接 / 联接点指向目录外的一律拒绝。
- 写入、删除、执行命令、打开网页、所有 MCP 工具默认“询问”；确认框显示完整命令或文件 diff，回车默认是“拒绝”。
- 删除、下载执行（`iwr | iex` 等）、关机、改系统设置等命令即使设为“允许”也每次确认。
- 用户拒绝时回给模型 `ok:false` 和原因；服务端不再二次确认。
- 界面进程开启 `contextIsolation` 和 `sandbox`，没有 Node 权限；外链一律交给系统浏览器。

## 远程控制（阶段 1，只读）

协议见 [`api/ws.md`](../../api/ws.md)。**开关默认开启**（产品决定），可在“本地 Agent 与连接器”面板的“远程控制（只读）”里关闭（再次打开时会弹出风险说明）；但**允许远程访问的文件夹默认一个不勾**，勾选之前其他设备读不到任何东西。老用户配置里已经保存过的开关状态保持不变。

- 连接用 `/ws?proto=2`：令牌只放 `Authorization` 头；首次连接服务端下发设备密钥（只此一次），连同设备 id 用 DPAPI 保存在 `agent.json` 的 `devices[服务器]`；之后每次连接用 `HMAC-SHA256(SHA-256(密钥), nonce + deviceId)` 回应挑战。旧版本留下的 12 位设备 id 不是 uuid，不会被当成已注册设备。
- 设备数量超过套餐上限时退回 proto=1（只能本机自用），面板里会提示去解绑旧电脑。被别处解绑 / 被别处顶掉时**不会自动重连**，面板里给“重新连接”，免得解绑形同虚设。
- 只有勾选过的目录（必须同时是已授权目录）才允许远程访问，默认一个不勾；只放行 `fs_list`、`fs_read`；本机的“总是允许”不继承；写入、删除、命令、打开网页、MCP 远程一律拒绝；重复的调用 id、已过期的调用、被 `tool.cancel` 的调用都不执行。远程结果里的本机完整路径会换成目录显示名，服务端只收到目录的 id 和显示名。
- 有远程调用在执行时：窗口顶部出现橙色横条（带“停止”，停止 = 关闭远程控制并取消在途调用）、任务栏出现橙色圆点、弹出系统通知；执行记录里标注“远程·发起端”。
- 主进程在每个发往服务器的请求上加 `X-Device-Proof`（本连接专用的 localToken，只在内存里；界面里带来的同名请求头会被丢弃），聊天请求带 `desktop:true` + 自己的 `deviceId`。界面选了另一台电脑时不覆盖 `deviceId`、不加 `desktop:true`。关掉“本机工具”不影响 Code 的本机会话。
- 还没做（阶段 2 / 3）：远程写入与命令、确认转发、远程 Code 会话。

## 调试

- `LUNARIS_THEME=dark|light` 强制主题；`LUNARIS_SERVER=http://…` 临时指定服务器；`LUNARIS_USER_DATA=目录` 使用独立的数据目录（不碰正在用的那份）。
- `LUNARIS_DEBUG_BREAK_TOKEN=1`：启动时把访问令牌弄坏，用来验证 401 自动刷新。
- `LUNARIS_AUTOMATION=步骤.json`：窗口加载后依次执行脚本、等待、截图并退出（验收用，格式见 `electron/automation.ts`）。
- 注意：如果环境里设了 `ELECTRON_RUN_AS_NODE`，Electron 会当成 Node 运行，要先清掉。

## 待做

无已知待做项。

## 安装包与自动更新

- Windows 打包：`npm run dist` → `release/Lunaris-Setup-<版本>.exe`（NSIS，未签名，安装时会提示“未知发布者”；有证书后设 `CSC_LINK` / `CSC_KEY_PASSWORD`）。
- macOS 打包：`npm run dist:mac` → `release/Lunaris-<版本>-mac-arm64.zip` 与 `release/Lunaris-<版本>-mac-x64.zip`（自动更新见 `electron/updaterMac.ts`）。
- 发布：在平台控制台“版本发布”页新建 windows 版本并上传安装包（服务端算 sha512 并生成 latest.yml）。客户端默认从 `服务器地址/api/v1/updates/windows` 检查。
- 流程：启动 30 秒后及每 6 小时检查，自动下载并校验 sha512，弹窗“重启并安装 / 稍后”（稍后则退出时自动安装）。接口返回 `force=true`（低于 minSupported 或标记强制）时弹窗只有“重启并安装”。无 blockmap，整包更新。
- 菜单“帮助 → 检查更新…”可手动检查；开发运行不检查。设置里可覆盖更新地址（自定义目录时，强制更新读同目录 `policy.json` 的 `minVersion`）。

## 登录方式（邮箱验证码、Google、找回密码、人机验证）

- 界面是共享包 `@lunaris/ui` 的登录页，页面来源就是服务器地址，所以 Cloudflare Turnstile 的主机名校验与网页版一致，脚本直接加载。
- 主进程代理（`electron/api.ts`）：`/auth/login`、`/auth/register`、`/auth/login/email`、`/auth/oauth/exchange` 成功后记下令牌；发验证码、找回密码、重置密码是公开接口，不带旧令牌。请求头带 `X-Lunaris-Client: Lunaris-Windows/<版本>`（运营统计按它区分客户端）。
- Google 登录（RFC 8252）：`electron/oauth.ts` 在 127.0.0.1 随机端口临时监听，用系统浏览器打开 `/auth/oauth/google/start?platform=windows&return=http://127.0.0.1:端口/callback&client_challenge=…`，回调只带一次性登录码，界面带 PKCE verifier 去 `/auth/oauth/exchange` 换令牌。5 分钟没完成或再次点击会放弃上一次。绑定 Google 用系统浏览器打开一次性绑定地址，授权后回应用刷新。
- 没做：`lunaris://` 协议与邀请链接的深链（目前在注册页手动输入或粘贴邀请码）。
## 高级编码（Pi）

在 Code 会话的“+ → 引擎”里选“高级编码”，且工作目录是本机文件夹时，由这台电脑运行 Pi（`@earendil-works/pi-coding-agent@1.5.0`，MIT，固定版本，随安装包附带在 `resources/agent`；界面里不出现 Pi 的任何窗口，“帮助 → 关于”里写 “Powered by Pi (MIT)”，并附许可证）。下面是桌面端的实现和以真实 Pi 核实过的细节。

- **怎么接进界面（共用界面包不用改）**：主进程拦截本机 Pi 会话的 `POST /chats/{id}/messages`，在本机运行 Pi，把 Pi 的事件映射成服务端 SSE 的同名事件（`message.start`、`delta.text`、`tool.call` / `tool.progress` / `tool.result`、`tool.confirm`、`usage`、`message.end`）流回界面；`POST /chats/{id}/approvals` 也在这里回答；建会话（`POST /chats`，`code.engine=pi` 且 `environment=local`）时记住用户选的文件夹（服务端不保存本机路径，存在 `<userData>/agent/chat-dirs.json`）。每轮结束先 `POST /chats/{id}/engine-messages` 写回，再关事件流，界面随后重新读取对话。
- **令牌**：`POST /agent/tokens` 签发（绑定会话），只放主进程内存，到期前 5 分钟或上游 401 时刷新（刷新令牌每次轮换，同会话串行），会话空闲 15 分钟 / 退出登录 / 应用退出时撤销（退出前最多等 3 秒让撤销发完）。**Pi 拿不到真实令牌**：主进程起一个只监听 `127.0.0.1` 随机端口的本地转发，Pi 的 `baseUrl` 指向它，Pi 只有一个一次性本地密钥；转发只放行 `POST /v1/chat/completions` 和 `GET /v1/models`，把真实令牌加到请求上，401 时刷新重试。这样令牌刷新不依赖环境变量（进程启动后改不了），Pi 的 `powershell` 工具执行的命令也读不到令牌。
- **启动 Pi**：用 Electron 自带的 Node（`ELECTRON_RUN_AS_NODE=1`，Node 24 ≥ 22.19）跑我们的启动器 `agent/launch.mjs`——它在加载 Pi 之前删掉 `ELECTRON_RUN_AS_NODE` 和入口路径，否则命令里启动的 Electron 程序（如 VS Code）会被当成 Node 运行而坏掉。参数：`--mode rpc --session-dir <userData>/agent/pi/sessions/<chatId> --continue --offline -nc -ne -e lunaris-guard.ts --no-mcp -ns -np --no-themes --no-approve --provider lunaris --model <slug> --append-system-prompt …`（`--no-approve` 不信任项目里的 `.pi` 配置 / 扩展；计划档另加 `--tools read,grep,find,ls`）。`PI_CODING_AGENT_DIR=<userData>/agent/pi/config/<chatId>`（不碰用户的 `~/.pi`）。
- **真实 Pi 1.5.0 的实测细节**：①入口是 `dist/bundle/cli.js`；②`models.json` 里 `apiKey` 必须写 `"$LUNARIS_LOCAL_KEY"`，裸名字会被当字面量；③一轮的结束是 `agent_settled`（之前先有 `agent_end`，重试 / 压缩可能还在后面）；④中止后是 `message_end{stopReason:"aborted"}`，不算错误；⑤Windows 的默认 `bash` 工具依赖 Git Bash，所以 `settings.json` 写 `{"defaultTools":["-bash","+powershell"]}`；⑥`edit` 的 diff 用 `result.details.patch`（标准 unified diff）。
- **权限**：`lunaris-guard.ts`（与云端沙箱共用同一份源文件，`infra/sandbox/pi/`）。`ask` 档下 `powershell / write / edit` 先发 `tool.confirm`（id 取最近一次 `tool.call` 的 id），3 分钟没回答按拒绝；`plan` 档拦截写入；`auto` 直接执行。工作目录必须是已授权文件夹（“添加代码 → 本机目录 → 选择文件夹…”会自动授权）。
- **停止与清理**：停止先发 `abort`，5 秒还没结束就 `taskkill /T /F` 结束进程树；关闭会话 / 登出 / 退出结束全部进程树并撤销令牌；Pi 的 stdin 在主进程崩溃时会被关闭，它会自己退出。
- **测试**：`electron/pi/pi.test.ts`（真实 Pi 录制的事件夹具喂映射器，含 U+2028 帧测试）和 `electron/pi/engine.test.ts`（用**真实 Pi** 跑完整链路：假 Lunaris 服务器 + 本地转发 + 令牌刷新 + 确认 / 计划档 / 中止 / 退出清理 + 命令环境干净）。需要先在 `agent/` 里 `npm ci --ignore-scripts`；设 `LUNARIS_PI_PACKAGED_DIR=<打包后的 win-unpacked>` 可改用打包后的 `Lunaris.exe` 当 Node 验证安装包的真实布局。
- **升级 Pi**：改 `agent/package.json` 的固定版本并重新生成锁文件，重跑上面的契约测试，灰度发布。

## 技能同步

登录后及 本地 Agent 面板 →“立即同步”：把启用的技能下载到 `%APPDATA%\Lunaris\skills\<技能名>`，按版本/ETag 增量，停用后删除本机副本，解压拒绝 `..` 和绝对路径。
