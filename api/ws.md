# 桌面端 WebSocket（`/api/v1/ws`）

服务端经这条连接把**本机工具调用**下发给用户的桌面客户端（Windows 本地 Agent、本地 MCP），客户端执行后回传结果。模型始终走服务端网关，只有工具在本机执行。

> 本文描述旧握手（proto=1），旧客户端仍可用，但**只能本机自用、不能被远程选中**。新客户端请用 `?proto=2`（设备注册 + HMAC 挑战、`tool.call` 的 `origin`/`policy`/`deadline`、`tool.cancel`、`state`），见 `api/CHANGES.md` §50。

## 连接

```
GET wss://<host>/api/v1/ws?device=<显示名>&deviceId=<稳定的设备标识，可选>
Authorization: Bearer <access token>
```

- 也可用 `?token=<access token>` 代替请求头。令牌只在握手时校验；连接建立后令牌过期不会断开，断线重连前请先刷新令牌。
- 令牌无效返回 HTTP 401。
- `deviceId` 不传则服务端生成，并在 `hello` 里告知；建议客户端保存下来，重连时带上。
- 每个用户可以同时连多台设备。本机自用时调用只发给请求里 `deviceId` 指定的那台（必须同时带 `desktop:true`，见下文）；服务端不再自动挑“最近注册工具”的设备。
- 服务端每 25 秒发一次 WebSocket ping，客户端按协议自动回 pong 即可。
- 全部为 JSON 文本帧，单帧不超过 4 MB。

## 消息

### 服务端 → 客户端

| type | 字段 | 说明 |
| --- | --- | --- |
| `hello` | `deviceId` | 连接成功后第一条 |
| `tools.registered` | `output`（接受的工具个数，字符串） | 对 `tools.register` 的确认 |
| `tool.call` | `id`, `tool`, `args`（JSON 对象） | 请执行 `tool`，用同一个 `id` 回结果 |

### 客户端 → 服务端

| type | 字段 | 说明 |
| --- | --- | --- |
| `tools.register` | `tools: [{name, description, inputSchema}]` | 声明本机可用的工具，**整体替换**之前的声明；连接建立后、以及本地 MCP 增减工具后都要发 |
| `tool.result` | `id`, `ok`, `output` 或 `error` | 成功：`ok:true` + `output`（文本）；失败或用户拒绝：`ok:false` + `error`（会原样告诉模型） |

示例：

```json
{"type":"tools.register","tools":[
  {"name":"fs_read","description":"读取授权目录内的文本文件",
   "inputSchema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}]}
```
```json
{"type":"tool.call","id":"c153012-1","tool":"fs_read","args":{"path":"C:/work/a.txt"}}
{"type":"tool.result","id":"c153012-1","ok":true,"output":"文件内容…"}
```

## 约定

- **工具名**：只能含字母、数字、下划线、连字符，最长 40 字符；不合法的会被服务端丢弃（`tools.registered.output` 是实际接受的个数，最多 64 个）。本地 MCP 的工具建议命名为 `mcp_<服务器>_<工具>`。
- **模型看到的名字**：服务端加前缀 `local__`（如 `local__fs_read`），避免与服务端工具冲突。
- **确认与权限由客户端负责**：写入、删除、执行默认应“询问”，确认卡片显示完整命令或文件 diff；用户拒绝就回 `ok:false` 加原因。服务端不对本机工具再做确认。
- **超时**：服务端最多等 5 分钟（包含用户在桌面端确认的时间）；超时按失败处理。调用期间连接断开也按失败处理。
- **输出大小**：`output` 超过 50,000 字符会被截断后交给模型，客户端请自行摘要或分页。
- **并发**：同一连接上可能有多个未完成的 `tool.call`，用 `id` 区分。

## 在聊天里启用

`POST /api/v1/chats/{id}/messages` 的请求体加 `"desktop": true` 与 `"deviceId": "<hello 里的 deviceId>"`（旧客户端以此证明请求来自这台电脑自己；proto=2 客户端改用请求头 `X-Device-Proof`）。不能证明本机来源的 `desktop:true` 返回 `403 remote.not_allowed`（§50）。该设备没有注册工具时，这个字段不起作用。聊天的 SSE 里，本机工具的调用与结果和服务端工具一样，以 `tool.call` / `tool.result` 事件出现。

## 查看已连接的设备

`GET /api/v1/desktop/devices`（= `GET /api/v1/me/devices`）→ `{"data":[{"id","deviceId","name","online","tools":["fs_read",…],…}],"remote":{…}}`。旧客户端连接只给 `legacy-xxxx` 展示 id，不暴露真实 deviceId（字段详见 §50）。
