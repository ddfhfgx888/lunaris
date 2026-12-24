-- +goose Up
-- 预置的团队套餐（00058）默认出现在官网上，排在已有套餐之后。席位数与价格由官网按套餐实际设置显示，文案里不写。
-- 只处理从没填过官网文案的团队套餐：管理员改过的不覆盖；没有 slug 为 team 的团队套餐时什么也不做。
UPDATE plans SET site_visible = true,
  site_sort = CASE WHEN site_sort = 0 THEN (SELECT COALESCE(max(site_sort), 0) + 10 FROM plans) ELSE site_sort END,
  site_text = '{
    "zh":{"tagline":"给团队的套餐，按席位计费","features":["独立的团队空间，和个人内容分开","用链接或邮箱邀请成员","共享对话、项目、助手和知识库","额度每人一份，或全队共用","按成员设置团队额度的月上限","用量和审计日志可以导出 CSV"]},
    "en":{"tagline":"For teams, billed per seat","features":["A team space, separate from personal content","Invite people by link or email","Shared chats, projects, assistants and knowledge","Limits per member, or pooled for the team","Monthly team credit caps per member","Usage and audit log export as CSV"]}
  }'::jsonb
WHERE slug = 'team' AND audience = 'team' AND site_text = '{}'::jsonb;

-- +goose Down
-- 文案可能已被管理员修改，回退时不动数据
SELECT 1;
