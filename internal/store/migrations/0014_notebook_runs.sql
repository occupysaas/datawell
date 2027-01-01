-- Running notebooks (B2). A session is one Python, for one person, notebook and cluster.
CREATE TABLE notebook_sessions (
    session_id  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    person      bigint NOT NULL REFERENCES users,
    notebook    bigint NOT NULL REFERENCES workspace_objects ON DELETE CASCADE,
    cluster_id  text NOT NULL REFERENCES clusters ON DELETE CASCADE,
    environment text NOT NULL DEFAULT '', -- where its Python runs. It never moves to another one.
    packages    text[] NOT NULL DEFAULT '{}', -- what %pip asked for
    stale       boolean NOT NULL DEFAULT false, -- its Python has to restart to get them
    runs        integer NOT NULL DEFAULT 0, -- how many cells began, which numbers them
    created_at  timestamptz NOT NULL DEFAULT now(),
    seen_at     timestamptz NOT NULL DEFAULT now(), -- renewed by the server that holds it
    ended_at    timestamptz,
    reason      text NOT NULL DEFAULT '' CHECK (reason IN ('', 'restarted', 'stopped', 'rights', 'crashed', 'lost'))
);
CREATE UNIQUE INDEX notebook_sessions_live ON notebook_sessions (person, notebook, cluster_id) WHERE ended_at IS NULL;
CREATE INDEX notebook_sessions_cluster ON notebook_sessions (cluster_id) WHERE ended_at IS NULL;
CREATE INDEX notebook_sessions_ended ON notebook_sessions (ended_at);

CREATE TABLE notebook_runs (
    run_id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id     uuid NOT NULL REFERENCES notebook_sessions ON DELETE CASCADE,
    cell           text NOT NULL, -- its ID in the page
    language       text NOT NULL,
    source         text NOT NULL, -- exactly what ran, so that a result never gets to another text
    number         integer, -- as the page shows it beside the cell
    state          text NOT NULL DEFAULT 'QUEUED' CHECK (state IN ('QUEUED', 'RUNNING', 'SUCCEEDED', 'FAILED', 'INTERRUPTED', 'DROPPED')),
    interrupted_at timestamptz, -- when somebody asked for it
    created_at     timestamptz NOT NULL DEFAULT now(),
    started_at     timestamptz,
    finished_at    timestamptz,
    bytes          bigint NOT NULL DEFAULT 0, -- of its outputs
    cleared        boolean NOT NULL DEFAULT false -- its outputs were deleted to make room
);
CREATE INDEX notebook_runs_session ON notebook_runs (session_id, run_id);
CREATE TABLE notebook_outputs (
    run_id bigint NOT NULL REFERENCES notebook_runs ON DELETE CASCADE,
    n      integer NOT NULL,
    data   json NOT NULL, -- written by the server from what it let through
    PRIMARY KEY (run_id, n)
);
