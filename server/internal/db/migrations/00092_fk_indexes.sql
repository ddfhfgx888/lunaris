-- +goose Up
-- 外键没有索引时，删除被引用的行要全表扫描；删除一个长对话会对 messages 逐条扫描。
CREATE INDEX IF NOT EXISTS messages_parent ON messages (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS user_sessions_user ON user_sessions (user_id);
CREATE INDEX IF NOT EXISTS api_keys_user ON api_keys (user_id);
CREATE INDEX IF NOT EXISTS org_members_user ON org_members (user_id);
CREATE INDEX IF NOT EXISTS projects_org ON projects (org_id);
CREATE INDEX IF NOT EXISTS files_project ON files (project_id) WHERE project_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS redeem_codes_batch ON redeem_codes (batch_id);

-- +goose Down
DROP INDEX IF EXISTS messages_parent, user_sessions_user, api_keys_user, org_members_user, projects_org, files_project, redeem_codes_batch;
