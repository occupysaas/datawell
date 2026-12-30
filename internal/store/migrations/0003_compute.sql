-- Environments that run people's code. The compatible API calls them clusters.
CREATE TABLE clusters (
    cluster_id text PRIMARY KEY,
    spec       jsonb NOT NULL, -- what was asked for, checked before it gets here
    name       text NOT NULL,
    size       text NOT NULL,
    person     bigint NOT NULL REFERENCES users, -- the only one whose code runs in it
    creator    bigint NOT NULL REFERENCES users,
    wanted     boolean NOT NULL, -- whether it should run
    run        integer NOT NULL DEFAULT 1, -- counts its environments. An earlier one is never used again.
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    stopped_at timestamptz,
    ended      text NOT NULL DEFAULT '' CHECK (ended IN ('', 'lost', 'account')) -- why, if nobody asked for it
);
CREATE INDEX clusters_person ON clusters (person);
CREATE TABLE cluster_events (
    event_id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    cluster_id text NOT NULL REFERENCES clusters ON DELETE CASCADE,
    at         timestamptz NOT NULL DEFAULT now(),
    type       text NOT NULL,
    user_id    bigint REFERENCES users -- empty if nobody asked for it
);
CREATE INDEX cluster_events_cluster ON cluster_events (cluster_id, at, event_id);

INSERT INTO object_kinds VALUES ('clusters', 'cluster');
INSERT INTO object_levels VALUES ('clusters', 'CAN_ATTACH_TO', 1), ('clusters', 'CAN_RESTART', 2), ('clusters', 'CAN_MANAGE', 3);
