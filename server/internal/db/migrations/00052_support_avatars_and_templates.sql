-- +goose Up
-- 客服坐席头像系统（支持自助更换、管理员审批流、本地安全持久化）与内置客服话术模板预设。

ALTER TABLE support_agents
  ADD COLUMN IF NOT EXISTS avatar_url         text        NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS pending_avatar_url text        NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS pending_avatar_at  timestamptz;

CREATE TABLE IF NOT EXISTS support_avatar_assets (
  id         text        PRIMARY KEY,
  mime       text        NOT NULL,
  data       bytea       NOT NULL,
  etag       text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE support_quick_replies
  ADD COLUMN IF NOT EXISTS is_preset boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS sort      int     NOT NULL DEFAULT 100;

-- 预置 12 条高频客服话术模板（幂等写入，已存在同 shortcut 时跳过）。
INSERT INTO support_quick_replies (title, shortcut, category, content, created_by, is_preset, sort)
SELECT v.title, v.shortcut, v.category, v.content, 'system', true, v.sort
FROM (VALUES
  ('欢迎人工接入', '/hi', 'general',
   '你好 {{用户昵称}}，我是 {{品牌名}} 人工客服「{{客服昵称}}」，已接手你的工单 #{{工单号}}。刚才 AI 助手记录的问题我已了解，正在为你进一步核查，请稍等片刻。', 10),
  ('核查未到账订单', '/order', 'billing',
   '{{用户昵称}} 你好，关于订单 {{订单号}} 支付后未到账的情况，我这边正在向支付网关同步状态。若网关确认已扣款，系统会自动补发对应权益；预计 {{预计时间}} 内会有结果，完成后第一时间通知你。', 20),
  ('订单补发完成通知', '/orderok', 'billing',
   '{{用户昵称}} 你好，你的订单 {{最近订单号}} 已核对并补发完成！现在可以刷新个人中心查看最新状态（当前套餐：{{当前套餐}}，到期时间：{{到期时间}}）。如有其他问题随时告诉我。', 30),
  ('限额窗口与额外用量说明', '/limit', 'billing',
   '{{用户昵称}} 你好，{{品牌名}} 套餐包含 5 小时与 7 天滚动使用窗口，达到上限后随时间自动释放。如需继续无缝使用，可在「设置 → 套餐与用量」中开启「额外用量」（你当前额外用量余额为 {{额外用量余额}}），超额部分将按量自动扣减。', 40),
  ('已重置限额窗口', '/resetok', 'billing',
   '{{用户昵称}} 你好，已为你临时重置 5 小时 / 7 天限额窗口（工单 #{{工单号}}）。请刷新页面后重新发起对话即可恢复使用；若仍有异常欢迎随时告知。', 50),
  ('签发补偿兑换码通知', '/comp', 'billing',
   '{{用户昵称}} 你好，非常抱歉给你带来不便！针对 {{补偿说明}}，已为你签发专属补偿兑换码：{{兑换码}}。请在「设置 → 套餐与用量 → 兑换码」中直接输入兑换生效。', 60),
  ('额外用量补发通知', '/creditok', 'billing',
   '{{用户昵称}} 你好，已为你的账号（{{用户邮箱}}）补发 {{补发金额}} 额外用量余额，目前可用余额为 {{额外用量余额}}。感谢你的理解与支持！', 70),
  ('模型报错排查引导', '/model', 'model',
   '{{用户昵称}} 你好，为了更快定位模型报错原因，麻烦补充一下：1）使用的模型名称；2）完整报错提示或截图；3）大致发生时间（{{补充说明}}）。收到后我会立刻核查对应上游渠道日志。', 80),
  ('临时密码重置通知', '/pwd', 'account',
   '{{用户昵称}} 你好，已为你的账号 {{用户邮箱}} 生成一次性临时密码：{{临时密码}}。为保障账号安全，使用临时密码登录后系统会引导你立即设置新密码。', 90),
  ('桌面端与本地 Agent 排查', '/desktop', 'desktop',
   '{{用户昵称}} 你好，桌面端与本地 Agent 异常可按三步排查：1）确认右上角「本地 Agent」在线；2）访问新目录时请在权限设置中授权或在确认卡中点击允许；3）如仍报错，请告知操作系统与客户端版本（{{版本号}}）。', 100),
  ('稍候核实反馈', '/wait', 'general',
   '{{用户昵称}} 你好，你的问题涉及 {{核查事项}}，我需要联系技术或财务同学进一步确认，预计在 {{预计时间}} 内回复你。期间你可以放心离开页面，有进展后这里会自动提醒。', 110),
  ('结单道别与邀请评价', '/bye', 'general',
   '{{用户昵称}} 你好，很高兴为你解决问题！本次工单 #{{工单号}} 我先标记为已解决。后续使用 {{品牌名}} 遇到任何疑问，随时点击右下角联系我们，也欢迎对本次服务进行评价，祝使用愉快！', 120)
) AS v(title, shortcut, category, content, sort)
WHERE NOT EXISTS (
  SELECT 1 FROM support_quick_replies q WHERE q.shortcut = v.shortcut
);
