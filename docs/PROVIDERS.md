# 上游协议与渠道设置（Providers）

Lunaris 的“渠道”可以是 OpenAI 兼容端点，也可以直接说各家厂商的**原生协议**。管理员在 **管理后台 → 模型 → 渠道与模型 → 渠道 → 添加渠道** 里选“接口类型”，只会看到那一种协议需要的字段。

> 本文的“最后核对日期”是 **2026-12-22**，依据是各厂商官方文档的当时版本。厂商会改参数规则（尤其是思考档位、temperature / top_p），
> 所以这些规则放在**数据文件**里（[`server/internal/gateway/modelcaps.json`](../server/internal/gateway/modelcaps.json)），
> 管理员也能在渠道上写覆盖规则，见“模型能力表”。**以下全部是依据文档实现并用模拟上游测试，没有对任何真实厂商账号做过联调**——上线前请用“测试渠道”按钮实测。

| 接口类型 | 协议 | 凭据 | 渠道级字段（`extra.cfg`） | 拉取模型 |
|---|---|---|---|---|
| OpenAI 兼容 | `/chat/completions`；直连 OpenAI 时部分模型走 `/responses` | API Key | `api`（`auto` / `responses` / `chat`） | `/models` |
| OpenRouter | OpenAI 兼容 + 专属设置 | API Key | `httpReferer`、`xTitle`、provider 偏好（见 `extra`） | 浏览器 |
| New API / One API | OpenAI 兼容 + 价格 / 余额同步 | API Key | — | `/models` |
| Google Gemini | `models/{m}:streamGenerateContent` | API Key（`x-goog-api-key`） | — | `/v1beta/models`（翻页，只留支持 generateContent 的） |
| Anthropic | `/v1/messages` | API Key（`x-api-key`） | `anthropicVersion`、`anthropicBeta` | `/v1/models`（翻页） |
| Google Vertex AI | Gemini 原生；Claude 走 `rawPredict` | Express Key（`AQ.…`）/ 服务账号 JSON / `ya29.` 令牌 | `project`、`location`（默认 global） | 无（手动添加模型） |
| Azure OpenAI / Foundry | OpenAI v1 路由（`/openai/v1/…`，chat 或 responses），或旧式 `api-version` 路由（只有 chat） | API Key（同时发 `api-key` 与 `Authorization: Bearer`） | `apiVersion`（留空 = v1 路由）、`deployments`（模型名 → 部署名）、`api` | 无（手动添加模型） |
| AWS Bedrock | Converse / ConverseStream | Bedrock API Key，或 IAM 访问密钥 JSON（SigV4） | `region`（必填） | foundation-models + inference-profiles |

## 通用规则

* 凭据（含服务账号 JSON、AWS 密钥）与 OpenAI 渠道的 Key 一样**加密保存**，接口永不回显，也不会写进日志或错误信息。
* 管理员填的 Base URL 一律经过 SSRF 防护（拒绝内网 / 保留地址，Azure 必须 https）；留空则用该协议的官方默认地址。模型服务在内网（Ollama、vLLM 等）时，设置环境变量 `LUNARIS_ALLOW_PRIVATE_NET=1` 放开，见 [SETUP.md](SETUP.md)。
* 原生协议渠道不能同时设为 New API / One API / OpenRouter 类型；它们没有“同步上游价格 / 余额”能力，在“成本覆盖率”里显示为不支持。
* 旧渠道不受影响：迁移 00055 给 `channels` 加了 `provider` 列（默认 `openai`），之前以 `openai` 类型保存的渠道（包括 Base URL 指向 `aiplatform.googleapis.com` 的旧 Vertex 配置）行为不变。
* 对外的 `/v1/chat/completions`（OpenAI 兼容开放接口）目前只会走 OpenAI 兼容类型的渠道；只配了原生协议渠道的模型调它会返回 `501 provider_unsupported`。站内聊天、混合模式、Code 模式、助手等都走协议适配器，不受此限。
* 图片 / 音频 / 视频生成目前仍要求 OpenAI 兼容渠道。
* OpenRouter 渠道导入的模型不带售价：启用了计费时先不启用，定价后再打开；没有启用计费时直接可用。
* **计费**：各协议的用量统一折算成“总输入 token（含缓存）/ 缓存读 / 缓存写 / 输出（含思考）”后走原有计费：Gemini 的 `promptTokenCount` 已含缓存、思考 token 计入输出；Anthropic / Bedrock 的总输入 = 未缓存输入 + 缓存读 + 缓存写。
* **思考内容回传**：Anthropic / Bedrock 的 thinking 块（带签名）、OpenRouter 的 `reasoning_details`、Gemini 3+ 的 `thoughtSignature` 会在工具调用循环里原样回传给同一协议；换协议时丢弃，不会发给别家。Claude 的 thinking 块另有绑定限制，见下文 Anthropic 一节。

## 模型能力表（思考档位 / 采样参数）

不同模型接受的参数不一样（例如新版 Claude 不再接受 `temperature`、`thinking.type=enabled`；Gemini 2.5 用 `thinkingBudget`，3 以后用 `thinkingLevel`，两者同时给会 400）。Lunaris 不把这些写死在适配器里：

1. 内置规则在 `modelcaps.json`，每条有匹配的模型名正则、依据说明与核对日期；
2. 渠道上的 `extra.cfg.caps` 可以加覆盖规则（优先于内置）；管理端“高级：模型能力覆盖”里直接写 JSON；
3. **模型不接受的参数不发**，并记在“测试渠道”返回的 `dropped` 里让管理员看见；
4. 找不到规则的**未知模型只发你明确设置的参数**，不替用户猜思考写法。

规则字段：`thinking`（`none|budget|level|adaptive`）、`levels`（本平台档位 → 厂商档位）、`budgets`（档位 → token 预算）、`minBudget/maxBudget`、`off`（怎么关闭思考）、`temperature/topP`（`false` = 不接受）、`thinkingDropsSampling`、`thoughtSignature`、`maxTokensParam`、`api`（`responses` = 该模型在直连 OpenAI / Azure v1 时走 `/responses`）。

## 各协议说明

### OpenAI（chat/completions 与 Responses）
* 渠道字段 `api`：`auto`（默认）只在直连 `api.openai.com`（或 Azure v1 路由）且能力表标明该模型需要时才走 `/responses`；`chat` 和 `responses` 表示强制。第三方兼容端点在 `auto` 下**永远**走 `/chat/completions`，请求内容不变。
* Responses 请求带 `store: false`，并把加密的推理项（`reasoning.encrypted_content`）在工具循环里原样带回；流式、工具多轮、非流式、用量与错误都已映射。
* 对第三方地址强制 `api=responses` 时不会套用内置能力表，参数需要自己用 `caps` 指定。

### Google Gemini（原生）
* 接口：`POST {base}/models/{model}:streamGenerateContent?alt=sse`，默认 base `https://generativelanguage.googleapis.com/v1beta`；密钥放 `x-goog-api-key` 头。
* Gemini 3 / 4 的工具调用必须回传 `thoughtSignature`：Lunaris 把签名拼进工具调用 ID（`<id>~<签名>`），随消息落库，**服务重启后仍然有效**；并行调用只有第一个调用带签名；历史里缺签名时用占位值 `skip_thought_signature_validator`。
* 请求以 model 消息结尾会 400，适配器会补一个用户轮。

### Anthropic（原生 Messages）
* 接口：`POST {base}/messages`，头 `x-api-key`、`anthropic-version`（默认 `2023-06-01`，可在渠道上改）。
* 新版 Claude（4.7 及以后）用 `thinking: {type: adaptive}` + `output_config.effort`；旧版用 `enabled + budget_tokens`；新版不发 `temperature / top_p`。
* **thinking 块绑定**（直连 Anthropic、Vertex 上的 Claude、Bedrock Converse 共用，代码在 `thinking_binding.go`）：较新的 Claude（文档列出 Fable / Mythos 5.1、5.2，Opus / Sonnet 5.5、5.6，Haiku 5.5）把 thinking 块与当时的 system / tools / 之前的消息绑定，其中任何一项变了再带回，可能得到 400“bound to a different conversation”。
  * **预防**：保存 thinking 块时一并保存指纹（模型名、system、工具定义、之前消息各自的哈希，不含原文），回放前重算，对不上的块不再带回；去掉过的块之后也不会再放回来（厂商要求带回的块首尾相接）。**进行中的工具轮例外**：厂商要求该轮的 thinking 块全部带回，所以这时即使变了也原样发送。
  * **重试**：收到这个 400 且还没有输出任何内容时，去掉历史里全部 thinking 块重试一次；再失败就如实上报。识别文字在 `thinkingBindingErrors`，可按需增加。
  * thinking 块目前只在同一次生成的工具循环里保存（不落库），也就是基本都处在“进行中的工具轮”，所以实际起作用的主要是重试。已知会触发的情形：工具循环到达上限的最后一轮不再带工具，等于改了 tools。
  * 重试会丢掉之前的思考内容，可能多花输出 token、影响质量，也会让提示词缓存失效。
  * **未验证**：以上依据 2026-12-22 的厂商文档，只用模拟上游测过；Vertex、Bedrock 返回这个错误时的确切措辞没有见过真实样本。测试版设置 `thinking.block_binding.prefix_mismatch_behavior`（请求头 `thinking-binding-controls-2026-08-01`）没有使用。
  * Azure 渠道只有 OpenAI 协议，没有 Foundry 上的 Claude（Anthropic 协议）路径，所以不涉及。

### Google Vertex AI
* 凭据三种：Express Mode Key（`AQ.…`，走 `x-goog-api-key`，路径 `/v1/publishers/google/models/…`）；服务账号 JSON（用 RS256 JWT 换 `cloud-platform` 访问令牌，令牌在内存里缓存到过期前）；`ya29.` 访问令牌。
* 服务账号 / 令牌需要 `project`，`location` 默认 `global`。Claude 模型自动走 `streamRawPredict`（`anthropic_version: vertex-2023-10-16`）。
* 旧配置（Base URL 指向 `aiplatform.googleapis.com`，类型 openai）继续走旧的识别逻辑。

### Azure OpenAI / Foundry
* v1 路由 `{endpoint}/openai/v1/chat/completions`（或 `/responses`，见上文 `api`），`model` 填**部署名**；用 `deployments` 把上游模型名映射到部署名。`apiVersion` 非空时走旧式 `/openai/deployments/{部署}/chat/completions?api-version=…`。
* 推理类模型（o 系列、gpt-5 及以后）使用 `max_completion_tokens`，不发 `temperature/top_p`（由能力表决定）。
* 只支持密钥，**不支持 Microsoft Entra ID**，也不支持 Foundry 上的 Claude（Anthropic 协议）。

### AWS Bedrock
* Converse / ConverseStream（AWS eventstream 二进制帧，带 CRC 校验）。认证：Bedrock API Key（Bearer），或 IAM 访问密钥（实现了 SigV4，已用 AWS 公布的示例签名核对）。
* 模型 ID 可填推理配置文件 ID（如 `global.anthropic.…`）。

### OpenRouter
* 仍是 OpenAI 兼容协议 + 专属设置：归属头、provider 路由偏好、`models` 回退、`reasoning_details` 回传、`usage.cost` 直接作为上游成本、流中途错误映射。

## 错误映射
各协议的 HTTP 状态与流中途的错误事件（Anthropic `event: error`、Bedrock 异常帧、Gemini `promptFeedback` / `finishReason`、OpenRouter 顶层 `error`）统一映射为平台的上游错误：限流 / 余额不足 / 模型不存在 / 内容被拒等，给用户友好提示，管理员日志保留原因（不含密钥）。

## 已实现并测试的 / 只按文档实现的 / 未完成的

* **已用模拟上游测试**（含计量与缓存 token）：OpenAI Responses（直连与 Azure v1）、Gemini、Anthropic、Vertex（Express Key、服务账号 JWT、Claude on Vertex）、Azure（v1 与旧式）、Bedrock（Bearer 与 SigV4、流、工具往返、异常帧）、OpenRouter。
* **在浏览器里用模拟上游走过完整流程**（添加渠道、导入模型、测试、两轮对话、上游 429 的提示、删除）：OpenAI 兼容（chat 与强制 responses）、DeepSeek 预设、OpenRouter、New API、One API、Gemini、Anthropic、Vertex（Express Key、访问令牌）、Azure（v1）、Bedrock（API Key、访问密钥）。Vertex 服务账号只有自动化测试。
* **没有用真实账号联调**：以上全部。Azure 只能模拟；AWS / Vertex 需要你自己的账号。
* **文档没取到、按 AWS 规范实现的**：SigV4 与 eventstream 帧的官方说明页、Bedrock 图片 / toolUse / reasoningContent 块的精确形状、`additionalModelRequestFields` 的思考写法、`inputTokens` 是否含缓存（假设不含）。
* **未实现**：
  * Azure Microsoft Entra ID 认证；
  * Bedrock 的 InvokeModel / `/anthropic/v1/messages` 路径（只做了 Converse）；
  * Vertex、Azure 的“拉取模型”（官方无对应的列表接口，需手动添加模型）；
  * 厂商的 prompt caching 开关（`cache_control` 默认不发）。
* DeepSeek、Moonshot、Qwen、MiniMax、xAI 等没有做专属适配，继续走 OpenAI 兼容协议。

## 官方文档来源（2026-12-22 查阅）
Gemini：<https://ai.google.dev/gemini-api/docs/generate-content/>（thinking、thought-signatures、api-errors）；Vertex：<https://docs.cloud.google.com/vertex-ai/generative-ai/docs/model-reference/inference>、<https://developers.google.com/identity/protocols/oauth2/service-account>；
Anthropic：<https://platform.claude.com/docs/en/api/messages>、`…/build-with-claude/streaming`、`…/extended-thinking`、`…/api/errors`、`…/build-with-claude/preserved-thinking/prefix-checks`、`…/preserved-thinking/fix-bound-to-a-different-conversation`；
Bedrock：<https://docs.aws.amazon.com/bedrock/latest/APIReference/API_runtime_ConverseStream.html>、`…/userguide/api-keys.html`；
Azure：<https://learn.microsoft.com/en-us/azure/foundry/openai/reference>、`…/api-version-lifecycle`、`…/how-to/reasoning`；
OpenRouter：<https://openrouter.ai/docs/api-reference/overview>、`/features/provider-routing`、`/use-cases/reasoning-tokens`、`/use-cases/usage-accounting`。
