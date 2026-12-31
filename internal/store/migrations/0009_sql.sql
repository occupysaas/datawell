-- Running SQL (Q1). A warehouse is only a name and settings. Behind it, each person gets
-- an environment of their own, which is a row in clusters.
CREATE TABLE warehouses (
    warehouse_id text PRIMARY KEY,
    name         text NOT NULL,
    asked_size   text NOT NULL, -- as the compatible API names it
    size         text NOT NULL, -- as the runner names it
    type         text NOT NULL,
    idle_minutes integer CHECK (idle_minutes = 0 OR idle_minutes BETWEEN 10 AND 43200), -- as in clusters
    tags         json NOT NULL DEFAULT '[]',
    creator      bigint REFERENCES users, -- empty for the one that is there from the start
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX warehouses_name ON warehouses (lower(name));
ALTER TABLE clusters
    ADD warehouse_id text REFERENCES warehouses ON DELETE CASCADE, -- empty for an ordinary cluster
    ADD stops integer NOT NULL DEFAULT 0, -- how often someone stopped the warehouse for this person
    ADD CONSTRAINT clusters_warehouse UNIQUE (warehouse_id, person);

INSERT INTO object_kinds VALUES ('warehouses', 'warehouses');
INSERT INTO object_levels VALUES ('warehouses', 'CAN_USE', 1), ('warehouses', 'CAN_MONITOR', 2), ('warehouses', 'CAN_MANAGE', 3);
WITH made AS (
    INSERT INTO warehouses (warehouse_id, name, asked_size, size, type)
    VALUES (left(replace(gen_random_uuid()::text, '-', ''), 16), 'SQL', 'Small', 'small', 'PRO') RETURNING warehouse_id
), object AS (
    INSERT INTO objects (kind, id) SELECT 'warehouses', warehouse_id FROM made
)
SELECT set_config('datawell.first_warehouse', warehouse_id, true) FROM made;
INSERT INTO object_grants (kind, id, level, group_id)
    SELECT 'warehouses', current_setting('datawell.first_warehouse'), 'CAN_USE', group_id FROM groups WHERE built_in = 'everyone';

-- Only the person who ran one sees it. Administrators don't either.
CREATE TABLE statements (
    statement_id text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    person       bigint NOT NULL REFERENCES users,
    warehouse_id text NOT NULL, -- which may be gone by now
    sql          text NOT NULL,
    state        text NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'RUNNING', 'SUCCEEDED', 'FAILED', 'CANCELED')),
    error_code   text NOT NULL DEFAULT '',
    error        text NOT NULL DEFAULT '',
    sql_state    text NOT NULL DEFAULT '',
    columns      json,
    row_count    bigint NOT NULL DEFAULT 0,
    byte_count   bigint NOT NULL DEFAULT 0,
    chunk_count  integer NOT NULL DEFAULT 0,
    truncated    boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    seen_at      timestamptz NOT NULL DEFAULT now(), -- renewed by the server that runs it
    environment  text NOT NULL DEFAULT '', -- where it runs
    loose        boolean NOT NULL DEFAULT false, -- its work there may still go on, until its server says that it ended
    finished_at  timestamptz
);
CREATE INDEX statements_unfinished ON statements (person) WHERE finished_at IS NULL;
CREATE INDEX statements_loose ON statements (environment) WHERE loose;
CREATE INDEX statements_created ON statements (created_at);
CREATE TABLE statement_chunks (
    statement_id text NOT NULL REFERENCES statements ON DELETE CASCADE,
    chunk        integer NOT NULL,
    row_offset   bigint NOT NULL,
    row_count    bigint NOT NULL,
    data         bytea NOT NULL, -- a JSON list of rows
    PRIMARY KEY (statement_id, chunk)
);
