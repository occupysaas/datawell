-- A confirmed version may leave workspace history while the job still exists.
ALTER TABLE job_sources ADD COLUMN content_hash bytea;
UPDATE job_sources s SET content_hash = v.content_hash FROM workspace_versions v
WHERE s.kind = 'notebooks' AND s.object_id = v.object_id::text AND s.version = v.version;

CREATE SEQUENCE job_run_ids;
CREATE TABLE job_runs (
    id bigint PRIMARY KEY DEFAULT nextval('job_run_ids'),
    job_id bigint NOT NULL REFERENCES jobs ON DELETE CASCADE,
    account bigint NOT NULL REFERENCES users,
    inputs json NOT NULL,
    settings json,
    phase text NOT NULL,
    result text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT '',
    started timestamptz NOT NULL DEFAULT now(),
    ended timestamptz,
    cancelled boolean NOT NULL DEFAULT false,
    holder text NOT NULL DEFAULT '',
    heartbeat timestamptz
);
CREATE INDEX job_history ON job_runs(job_id,id);
CREATE TABLE job_tokens (
    caller bigint NOT NULL REFERENCES users,
    token text NOT NULL,
    job_id bigint NOT NULL,
    run_id bigint UNIQUE NOT NULL,
    ended timestamptz,
    PRIMARY KEY(caller,token)
);
CREATE TABLE job_steps (
    id bigint PRIMARY KEY DEFAULT nextval('job_run_ids'),
    run_id bigint NOT NULL REFERENCES job_runs ON DELETE CASCADE,
    key text NOT NULL,
    object_id text NOT NULL,
    version integer NOT NULL,
    language text NOT NULL,
    content bytea NOT NULL,
    phase text NOT NULL DEFAULT 'PENDING',
    result text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT '',
    uncertain boolean NOT NULL DEFAULT false,
    started timestamptz,
    ended timestamptz,
    UNIQUE(run_id,key)
);
CREATE TABLE job_results (
    step bigint REFERENCES job_steps ON DELETE CASCADE,
    cell integer,
    data json NOT NULL,
    created timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(step,cell)
);
ALTER TABLE clusters ADD COLUMN job_run bigint UNIQUE;
