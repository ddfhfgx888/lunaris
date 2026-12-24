# 共享字体

| 用途 | 字体 | 许可 | 文件 |
| --- | --- | --- | --- |
| 无衬线（界面、正文） | Inter（可变字体：字重 100–900、光学尺寸） | OFL 1.1 | `inter_variable.ttf` |
| 衬线（大标题、问候） | Newsreader（可变字体，含斜体） | OFL 1.1 | `newsreader_variable.ttf`、`newsreader_italic_variable.ttf` |

两者都是开源字体，用来替代 Claude 使用的商业字体（Anthropic Sans ≈ Styrene，Anthropic Serif ≈ Tiempos）。
中文没有内置字体，走系统字体：无衬线用微软雅黑 UI / 苹方 / HarmonyOS Sans / Noto Sans SC，标题里的中文也用同一类无衬线的粗体（衬线中文字体在多数设备上太细）。

- **Web / Electron**：由 `@lunaris/ui` 通过 npm 包 `@fontsource-variable/inter`、`@fontsource-variable/newsreader` 自带，不需要联网下载。
- **Android**：把 `*.ttf` 复制到 `res/font/`（文件名已经是合法的资源名），用 `FontFamily(Font(R.font.inter_variable, variationSettings = ...))` 指定字重。字重规范见 `tokens.json` 的 `font.weight`。
- 字体家族名和字重都写在 `../tokens.json` 的 `font` 里，改字体只改那里。
