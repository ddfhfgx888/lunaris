-- +goose Up
-- 官网套餐展示：是否公开、顺序、突出、价格方式、按钮链接与中英文文案。公开接口见 httpapi/plan_site.go。
-- 默认不公开：管理员自建的（可能是内部用的）套餐不会因为升级而出现在官网上。

ALTER TABLE plans
  ADD COLUMN site_visible   boolean NOT NULL DEFAULT false,
  ADD COLUMN site_highlight boolean NOT NULL DEFAULT false,
  ADD COLUMN site_sort      int     NOT NULL DEFAULT 0,
  ADD COLUMN site_price     text    NOT NULL DEFAULT 'auto' CHECK (site_price IN ('auto','free','contact')),
  ADD COLUMN site_cta_url   text    NOT NULL DEFAULT '',
  ADD COLUMN site_text      jsonb   NOT NULL DEFAULT '{}';   -- {"zh":{"name","tagline","badge","cta","features":[]},"en":{…}}

UPDATE plans SET site_sort = o.n * 10
  FROM (SELECT id, row_number() OVER (ORDER BY tier, created_at) AS n FROM plans) o WHERE o.id = plans.id;

-- 预置六档默认公开，并带中英文说明（只写档位之间的区别，不写数字额度）
UPDATE plans SET site_visible = true, site_highlight = (plans.slug = 'pro'), site_text = v.t::jsonb
FROM (VALUES
  ('free',  '{"zh":{"tagline":"日常问答，随时打开就能用","features":["基础档模型","项目、文件与记忆","少量基础图片","网页、Windows 与 Android 客户端"]},
              "en":{"tagline":"Everyday questions, whenever you need them","features":["Basic models","Projects, files and memory","A few basic images","Web, Windows and Android apps"]}}'),
  ('plus',  '{"zh":{"tagline":"加入主力模型，应付每天的工作","features":["基础档与主力档模型","更高的用量上限","更多基础图片","远程读取自己电脑上的文件"]},
              "en":{"tagline":"Mainstream models for daily work","features":["Basic and standard models","Higher usage limits","More basic images","Remote read access to your own computer"]}}'),
  ('pro',   '{"zh":{"tagline":"全部模型，适合写作、研究与编码","badge":"推荐","features":["全部模型","基础与高级图片","进一步提高的用量上限","远程控制自己的电脑"]},
              "en":{"tagline":"Every model, for writing, research and code","badge":"Recommended","features":["All models","Basic and advanced images","Much higher usage limits","Remote control of your own computer"]}}'),
  ('elite', '{"zh":{"tagline":"全部模型，给每天长时间使用的人","features":["全部模型","用量高于上一档","更多同时进行的回复"]},
              "en":{"tagline":"Every model, for long daily use","features":["All models","Higher limits than the tier below","More replies at the same time"]}}'),
  ('ultra', '{"zh":{"tagline":"全部模型，适合同时推进多件事","features":["全部模型","用量高于上一档","更多同时进行的回复"]},
              "en":{"tagline":"Every model, for several jobs at once","features":["All models","Higher limits than the tier below","More replies at the same time"]}}'),
  ('max',   '{"zh":{"tagline":"用量上限最高的一档","features":["全部模型","最高的用量上限","最多同时进行的回复"]},
              "en":{"tagline":"The highest usage limits","features":["All models","The highest usage limits","The most replies at the same time"]}}')
) AS v(slug, t) WHERE plans.slug = v.slug;

-- +goose Down
ALTER TABLE plans DROP COLUMN site_text, DROP COLUMN site_cta_url, DROP COLUMN site_price, DROP COLUMN site_sort, DROP COLUMN site_highlight, DROP COLUMN site_visible;
