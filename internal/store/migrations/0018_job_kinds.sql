ALTER TABLE jobs ADD COLUMN submitted boolean NOT NULL DEFAULT false;
-- A job's SQL is tracked like any other, but nobody finds it among their own.
ALTER TABLE statements ADD COLUMN job boolean NOT NULL DEFAULT false;
ALTER TABLE job_tokens ADD COLUMN submitted boolean NOT NULL DEFAULT false;
ALTER TABLE job_steps ADD COLUMN kind text NOT NULL DEFAULT 'notebooks',
    ADD COLUMN content_hash bytea,
    ADD COLUMN query_defaults json;
UPDATE job_sources s SET content_hash = v.content_hash FROM workspace_versions v
WHERE s.kind = 'files' AND s.object_id = v.object_id::text AND s.version = v.version;
