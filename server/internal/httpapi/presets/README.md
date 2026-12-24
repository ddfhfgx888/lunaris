# 模型预设库

`*.json` 按厂商 / 系列分文件，经 `go:embed` 编译进后端；`_meta.json` 记录版本与来源说明。
由 `scripts/gen-presets/gen.mjs` 生成（说明见 `scripts/gen-presets/README.md`），**不要手改生成结果**，要调整请改 `scripts/gen-presets/seed/*.json` 后重新生成。

## 规则结构

每条规则：`id`（全库唯一）、`family`、`vendor`、`priority`（大的先匹配，同优先级按文件与书写顺序）、
`patterns`（正则列表，匹配前模型名已去掉 `厂商/` 前缀与 `:tag` 后缀并转小写，大小写不敏感）、
`kind`（chat / embedding / rerank / image_gen / video_gen / tts / transcription / realtime / moderation；非 chat 默认不启用）、
`contextWindow`、`maxOutput`、`capabilities`、`inputModalities`、`reasoning`（见 api/CHANGES.md 第 23.4 节）、
`thinkingVisibility`、`supportsStreaming`、`temperatureMin/Max`、`topPMin/Max`、`defaultEnabled`、`source`（可多个）、`updatedAt`。

## 数据来源与许可

| 来源 | 取了什么 | 许可 / 处理方式 |
| --- | --- | --- |
| curated（本项目） | 正则、各家思考参数的写法（OpenAI `reasoning_effort`、Claude / Gemini thinking budget、DeepSeek / GLM 开关、Qwen3 `enable_thinking`、Grok `reasoning_effort` 等）、手工校正 | 本项目自有 |
| cherry-studio | 仅事实性数据：模型名、上下文长度、最大输出、能力、思考控制方式 | AGPL-3.0。**只提取事实，未拷贝代码、文件结构或注释**，规则用本项目自己的结构重新组织 |
| rikkahub | 仅作模型名参考，没有规则引用它 | AGPL-3.0。不拷贝任何代码 |
| lobe-chat | 仅事实性数据：上下文长度、最大输出、能力 | LobeHub Community License，只提取事实 |
| LiteLLM `model_prices_and_context_window.json` | 上下文长度、最大输出、能力、模式 | MIT |
| models.dev `api.json` | 上下文长度、最大输出、能力、输入模态 | MIT |
| OpenRouter `/api/v1/models` | 上下文长度、最大输出、输入模态、支持的参数（交叉核对） | 公开 API |
| LibreChat、one-api、open-webui、NextChat | 模型名参考 | MIT / Apache-2.0 等宽松许可，仅作名称参考 |

模型名、数字参数（上下文长度等）属于事实，不受版权保护；本库不包含任何上述项目的源码或注释原文。

## 运行时更新

管理员可调用 `POST /platform/model-presets/refresh` 联网拉取 LiteLLM / models.dev / OpenRouter，
把上下文长度、最大输出、能力合并成“覆盖层”（存 `settings.model_presets_overlay`），只补全 / 修正事实，不改动这里的 reasoning 写法；
`DELETE /platform/model-presets/overlay` 清除覆盖层。
