-- +goose Up
-- 渠道的上游协议类型。纯增量：已有渠道全部落在默认值 openai（OpenAI 兼容），行为不变。
-- 各协议的附加配置（区域、项目、部署名映射等）存在已有的 channels.extra 里（cfg 对象）；密钥仍在 keys_enc（同一套加密）。
ALTER TABLE channels ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT 'openai'
  CHECK (provider IN ('openai','gemini','anthropic','vertex','azure','bedrock'));

-- +goose Down
ALTER TABLE channels DROP COLUMN IF EXISTS provider;
