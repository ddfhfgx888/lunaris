-- +goose Up
ALTER TABLE projects ADD COLUMN visibility text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private','team'));
ALTER TABLE chats ADD COLUMN team_shared boolean NOT NULL DEFAULT false;
ALTER TABLE chats ADD COLUMN kb_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE messages ADD COLUMN author_id uuid REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX chats_team_shared ON chats (org_id, updated_at DESC) WHERE team_shared;

CREATE TABLE knowledge_bases (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX knowledge_bases_org ON knowledge_bases (org_id);

CREATE TABLE kb_documents (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kb_id       uuid NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name        text NOT NULL,
  mime        text NOT NULL DEFAULT '',
  size        integer NOT NULL DEFAULT 0,
  data        bytea NOT NULL,
  status      text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','processing','ready','error')),
  error       text NOT NULL DEFAULT '',
  chunk_count integer NOT NULL DEFAULT 0,
  embed_model text NOT NULL DEFAULT '',
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX kb_documents_kb ON kb_documents (kb_id, created_at);

CREATE TABLE kb_chunks (
  id        bigserial PRIMARY KEY,
  doc_id    uuid NOT NULL REFERENCES kb_documents(id) ON DELETE CASCADE,
  kb_id     uuid NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
  org_id    uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  seq       integer NOT NULL,
  content   text NOT NULL,
  embedding real[] NOT NULL
);
CREATE INDEX kb_chunks_kb ON kb_chunks (kb_id);
CREATE INDEX kb_chunks_doc ON kb_chunks (doc_id);

CREATE TABLE project_kbs (
  project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  kb_id      uuid NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
  PRIMARY KEY (project_id, kb_id)
);
CREATE TABLE assistant_kbs (
  assistant_id uuid NOT NULL REFERENCES assistants(id) ON DELETE CASCADE,
  kb_id        uuid NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
  PRIMARY KEY (assistant_id, kb_id)
);

UPDATE roles SET permissions = permissions || '{kb:manage,space:manage}'::text[]
 WHERE org_id IS NULL AND key IN ('owner','admin');

-- +goose Down
UPDATE roles SET permissions = array_remove(array_remove(permissions,'kb:manage'),'space:manage');
DROP TABLE assistant_kbs, project_kbs, kb_chunks, kb_documents, knowledge_bases;
DROP INDEX chats_team_shared;
ALTER TABLE messages DROP COLUMN author_id;
ALTER TABLE chats DROP COLUMN kb_ids;
ALTER TABLE chats DROP COLUMN team_shared;
ALTER TABLE projects DROP COLUMN visibility;
