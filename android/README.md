# Lunaris Android

Kotlin + Jetpack Compose 原生客户端。

## 环境

| 需要 | 说明 |
| --- | --- |
| Android Studio（最新稳定版） | 自带 JDK 21 与 SDK 管理器，最省事 |
| 或：JDK 21 + Android SDK 命令行工具 | SDK Platform 35、Build-Tools 35 |

首次用 Android Studio 打开 `android/` 目录即可（会自动生成 `local.properties` 并下载 Gradle）。
命令行构建（Windows 用 gradlew.bat）：

```bash
./gradlew :app:assembleDebug     # 出 APK：app/build/outputs/apk/debug/
./gradlew :app:testDebugUnitTest # SSE 解析、Artifacts 解析、消息树等纯逻辑测试
```

### Windows 命令行构建

- 可以用 Android Studio 自带的 JDK（安装目录下的 `jbr`，设为 `JAVA_HOME`）；SDK 路径写在 `local.properties` 的 `sdk.dir`。
- 报 “Unable to establish loopback connection” 时设 `JAVA_TOOL_OPTIONS=-Djdk.net.unixdomain.tmpdir=C:\temp\jdkuds`（目录需存在）。
- 单元测试报 “Could not find or load main class Files\…” 时，检查系统 PATH 里是否有带引号的条目，构建前在当前窗口去掉即可。

## 联调

模拟器里服务器地址填 `http://10.0.2.2:8080`（宿主机上的 `go run ./cmd/backend`）。
除 `10.0.2.2` / `localhost` 外只允许 HTTPS（见 `res/xml/network_security_config.xml`）。

## 结构

```
app/src/main/java/app/lunaris/
├─ net/        Ktor 客户端：令牌自动刷新、SSE 流式、上传；与后端 JSON 对应的数据类
├─ data/       本地设置（DataStore）、消息树（分支/版本）、Artifacts 解析
└─ ui/
   ├─ theme/   Tokens.kt（由 design-tokens 自动生成，勿手改）+ Theme.kt（扁平配色：近白底、白卡片、黑色主按钮；字体、间距、弹簧参数。设计文档里的磨砂层已按“更像 Claude / ChatGPT”的要求放弃）
   ├─ components/ 扁平卡片与阴影、按压缩放、按钮、输入框、分组设置行
   ├─ chat/    对话页：侧栏抽屉、顶栏、消息、输入框、模型/工具/Artifacts 底部 Sheet
   └─ screens/ 服务器、登录注册、设置（账户卡、余额与兑换码、颜色模式）、用量，以及侧栏功能页：项目、助手、连接器、技能、记忆
```

## 已实现

- 服务器地址、登录 / 注册（邀请码、待审核提示、首个账号初始化提示）、多组织切换、退出
- 对话：流式输出、停止、重新生成、编辑后分支、`‹ 2/3 ›` 版本切换、长按菜单（复制/编辑/重新生成）
- 思考过程折叠、工具步骤时间线、MCP 调用确认（允许 / 拒绝）、搜索引用来源卡片
- “添加到会话”面板：相机 / 照片 / 文件上传（≤ 20MB）、联网搜索、云端沙箱、连接器、技能、记忆
- 临时对话、助手 / 项目选择、侧栏按时间分组、搜索、置顶、重命名、删除
- Artifacts 底部 Sheet：预览 / 代码、版本切换；HTML、SVG 在隔离的 WebView 中渲染
- 设置：账户卡、余额与兑换码、用量、颜色模式、更换服务器；侧栏功能页：项目、助手、连接器、技能、记忆（均可增删改）
- 品牌名与主色来自后台 `/bootstrap`，代码里没有任何预设人设或问候人设

## 新后端功能

- 思考强度：模型胶囊显示“模型 + 强度”，点开选择低 / 中等 / 高，只对 `GET /models` 返回 `efforts` 的模型发送
- 语音听写：麦克风按钮录 m4a（需麦克风权限）→ `POST /transcribe` → 文字追加到输入框；`transcribeConfigured` 为假时隐藏
- 研究：“添加到会话”里的开关，请求带 `research: true`；`researchConfigured` 为假时隐藏
- 权限：“添加到会话”里的“权限”页，每次询问 / 自动，`PUT /me/preferences`；平台禁用自动时置灰
- 定时任务：侧栏入口，模板、新建 / 编辑、启停、立即运行并轮询运行记录、点运行记录打开生成的对话

## 界面

主页是放射标记 + 问候语 + 圆角输入框；
输入框未聚焦时单行，聚焦后展开为“＋ / 模型胶囊 / 发送”；＋ 打开“添加到会话”面板（相机、照片、文件，联网搜索、沙箱、连接器、技能、记忆）。
侧栏：品牌名 + 搜索，功能入口（项目、助手、Artifacts 总览、连接器、技能、记忆），已置顶 / 最近使用，底部头像（进设置）与“新建会话”。
配色全部取自共享令牌（design-tokens → Tokens.kt），设置里可选颜色模式（跟随系统 / 浅色 / 深色）、字体样式（默认 / 衬线）、触感反馈。纯西文的大标题用衬线，含中文时用系统无衬线。

## Chat / Code 与设置

- 顶栏中间的 Chat | Code 切换：Code 模式强制启用云端沙箱、有单独的空状态与快捷提示，Code 下创建的对话只在 Code 的侧栏里出现（对话归类只记在本机）
- 设置（参照 Claude）：常规（颜色模式、字体样式、文字大小、减少动效、触感、听写语言）、账户、隐私、账单（积分/兑换码）、使用情况、功能（搜索/研究/沙箱/记忆开关、工具确认、默认思考强度），以及记忆、Skills、连接器、定时任务入口
- 定时任务页：我的 / 模板 页签、空状态、模板卡片；Artifacts 页：创建新内容、全部 / 我的 / 与您共享页签、缩略卡片
- 全应用不再出现月亮图标（启动图标改为对话气泡）

## 字体与许可

与 `design-tokens/fonts` 同源：无衬线 Inter、衬线 Newsreader（可变字体，SIL OFL 1.1）。
字体文件复制在 `app/src/main/res/font/`（改字体时从 `design-tokens/fonts` 重新复制），许可全文在 `app/src/main/assets/licenses/`。
中文字符自动回退到系统字体；正文字重取 500（令牌里是 440，手机上的中文偏细）。

## 待做

- 侧栏里 Claude 有而本平台后端暂时没有的入口：设备；“与您共享”的 Artifacts（后端暂无共享）
- 连接器的单工具权限（每次询问 / 始终允许 / 禁用）；“设备”入口（桌面端本地工具）

- Room 本地缓存与 `/ws` 变更推送（设计 8.12）；断线续传（后端尚无 `/chats/:id/stream`）
- 代码高亮（Highlights）、LaTeX（JLatexMath）、Mermaid
- 令牌改用 Android Keystore 加密保存（目前存在应用私有 DataStore）
- 正式图标与签名配置
