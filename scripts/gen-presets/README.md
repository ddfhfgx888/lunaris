# 模型预设库生成脚本

生成 `server/internal/httpapi/presets/*.json`。可重复运行，输出稳定（相同输入得到相同结果）。

```
node scripts/gen-presets/gen.mjs --fetch          # 缓存缺失时联网下载 LiteLLM / models.dev / OpenRouter 到 .cache/
node scripts/gen-presets/gen.mjs                  # 只用本地参考项目与已有缓存
node scripts/gen-presets/check.mjs gpt-4o-2024-08-06 o3-mini-high   # 用生成结果试匹配模型名
```

仓库里提交的预设是一次快照，只含事实字段（模型名、上下文长度、最大输出、能力、模态、思考档位）。
生成它时用到了本地的 `references/` 目录（不随仓库发布）；没有该目录时脚本默认拒绝运行，避免覆盖掉现有规则，
加 `--partial` 可以只用种子规则与公开来源重建（覆盖面明显变小）。日常调整建议直接改 `seed/*.json` 并对照结果。

可选参数：`--cache DIR`、`--refs DIR`（默认仓库根的 `references/`）、`--out DIR`、`--date YYYY-MM-DD`。

- `seed/*.json`：我们自己整理的规则（正则、思考档位写法、采样范围）和 `adjust` 手工校正，是最高优先级的输入。
- 参考项目（`references/`）与联网来源只读取**事实性数据**（模型名、上下文长度、最大输出、能力、输入模态、思考控制方式），用本项目自己的结构重新组织；不拷贝代码、文件结构或注释。
- `.cache/` 是下载缓存，不进版本库。
- 来源与许可说明见 `server/internal/httpapi/presets/README.md`。
