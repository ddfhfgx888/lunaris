# @lunaris/ui

Lunaris 的界面包：**网页和桌面壳（Electron / Tauri）共用同一份 React 界面**。聊天、Markdown 渲染、Artifacts、设置、账户、组织控制台和平台控制台都在这里；`web/` 只是一个很薄的网页入口。

## 在宿主里使用

```tsx
import { LunarisApp } from '@lunaris/ui';
import '@lunaris/ui/styles.css';

createRoot(el).render(
  <LunarisApp host={{
    platform: 'windows',                         // 登录时上报，设备管理里显示
    apiBase: 'https://你的域名/api/v1',            // 网页同源部署时可省略（默认 '/api/v1'）
    storage: { get, set, remove },               // 令牌与偏好的存取；默认 localStorage，桌面端建议换成系统凭据库
    openExternal: url => shell.openExternal(url),// 打开外部链接；默认新标签页
  }} />,
);
```

- `host` 只在应用启动前读取一次；也可以先调 `configureHost(partial)`。
- 样式只有一份：`@lunaris/ui/styles.css`（Tailwind v4 + 由 `design-tokens/tokens.json` 生成的 CSS 变量）。宿主的构建需要装 `tailwindcss` 与 `@tailwindcss/vite`（或对应的 PostCSS 插件）。
- 暗色模式：跟随系统，也可在侧边栏账户菜单里手动切换；宿主也可以直接给 `<html>` 设置 `data-theme="light|dark"`。

## 目录

| 路径 | 内容 |
| --- | --- |
| `src/App.tsx` | 入口组件 `LunarisApp`：启动、登录、视图切换 |
| `src/lib/api.ts` | API 客户端、SSE 流式解析、`HostConfig`（宿主适配） |
| `src/lib/tree.ts` `artifacts.ts` | 消息树（分支/版本）、Artifact 解析 |
| `src/components/` | `ChatView`（聊天）、`Sidebar`、`Composer`、`MessageBody`、`ArtifactPanel`、`Settings`、`Account`、`Admin`、`Console`、`Shell`、`ui`（通用小组件） |
| `src/styles/` | `global.css`；`tokens.css` 由脚本生成，不要手改 |

## 桌面端特有能力（本地 Agent、本地 MCP）

界面包本身不含这部分。桌面壳需要：

1. 用 [api/ws.md](../../api/ws.md) 里的 WebSocket 协议连接服务端，注册本机工具并执行 `tool.call`；
2. 在聊天请求里带 `desktop: true`。目前 Composer 没有桌面专属开关，需要时在 `ChatView.send` 的请求体里按宿主能力加上。

## 开发

```bash
npm install                 # 在仓库根目录（npm workspaces）
npm run web                 # 开发服务器 http://localhost:5173，代理 /api 到 127.0.0.1:8080
npm run typecheck
npm run build:web
node scripts/build-tokens.mjs        # 改了 design-tokens/tokens.json 之后，重新生成 Web 的 CSS 变量
```
