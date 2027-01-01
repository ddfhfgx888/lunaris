# Lunaris Code

## 原生终端与桌面端

在仓库根目录运行 `npm run code:native`。构建需要 Go、Node.js、npm 和 tar。Windows x64 的入口是 `windows/desktop/bin/win-x64/lunaris.exe`，请保留同目录的 `lunaris-opencode.exe`。首次运行会打开设备授权页，登录后进入全屏工作台。桌面端新建编码会话时选择本机目录即可使用 OpenCode，云端继续使用已有引擎。

- 在工作目录运行 `lunaris`。用 `/model` 切换模型，`/session` 恢复同目录会话，`/diff` 查看变更。默认使用 ask 权限。
- 本机登录凭据保存在 `~/.lunaris/auth.json`，会话记录位于 `~/.lunaris/sessions`。桌面端使用自己的登录态。全局 MCP 配置位于 `~/.lunaris/mcp.json`，仅在信任项目时设置 `LUNARIS_TRUST_PROJECT_MCP=1` 读取项目的 `.mcp.json`。
- 发布前运行 `npm run code:native -- windows-amd64 darwin-arm64 darwin-amd64 linux-amd64 linux-arm64`，再运行 `npm run build:web`。官网构建会复制 `cli/native` 中已有的二进制文件。请检查各平台下载文件齐全。
- 测试时设置 `TEST_OC` 指向 OpenCode 可执行文件，在 `cli/app` 运行 `go test ./... -count=1`。设置 `TEST_LUNARIS_BIN` 指向配套的 lunaris 可执行文件，在 `windows/desktop` 运行 `npm test` 验证桌面桥接。

## 旧版 Pi 命令行

在源码仓库根目录使用 Node 24 和 npm。CLI 与桌面端复用同一版本的 Pi、权限扩展、流式输出和本地转发。命令在本机项目目录执行。

```sh
npm ci --prefix windows/desktop/agent --ignore-scripts
npm run code -- --setup
npm run code -- --models
npm run code -- --dir ./web "梳理登录页组件和状态来源"
npm run code -- --dir ./web --ask
```

配置向导会要求输入站点根地址。打开终端给出的本站设备授权网址，核对设备码、站点和账号后批准。选中的站点和默认模型写入用户目录的 `.lunaris/code.json`。也可以跳过向导，使用 `--host` 和 `--model`。仅允许 HTTPS 和本机回环 HTTP。

- 默认计划模式仅提供读取、列目录和搜索工具。修改项目时显式传入 `--ask`，核对提示里的动作和参数，再输入 yes。该模式需要交互终端。授权目录与工具规则不能替代操作系统隔离，运行命令前检查项目内容。
- 交互模式支持 `/models`、`/model 模型名`、`/new` 和 `/exit`。切模型会开始新会话。退出时清理临时会话目录。异常终止时可能有残留。
- 设备授权令牌仅在进程内使用，退出后下次启动重新授权。Pi 仅接触本机临时转发密钥。若使用已有代理令牌，请通过安全的环境变量注入 `LUNARIS_AGENT_TOKEN` 并显式设置 `LUNARIS_HOST` 或 `--host`。不用时在账户设置中撤销令牌。调用按当前空间的模型权限和额度计算。
- 这版只运行本地会话，尚未加入桌面端设备配对、远程会话同步、技能市场或系统凭据库。终端引导目前使用中文。
- 用 --thinking medium 指定推理强度，可选 none、low、medium、high、max。是否支持由模型和站点决定。
- 用 --skill ./目录/SKILL.md 指定可信指令文件，可重复。路径相对 --dir 解析。内容会加入系统提示并发往所选模型，单个文件最多 16 KiB。不会自动执行技能目录下的脚本。

## 独立安装

在私有仓库根目录运行 npm ci，再运行 npm run code:pack。生成 cli/dist/lunaris-code-0.1.0.tgz，包含启动器、权限扩展和依赖锁。目标设备安装 Node 24 后运行 npm install -g ./lunaris-code-0.1.0.tgz --ignore-scripts，再运行 lunaris --setup。安装时需要能下载 Pi 依赖。包仅供私有分发。

验证命令为 `node --test cli/lunaris.test.mjs`。安装 Pi 后会用本地模拟服务完成一次真实的 Pi 只读运行。
