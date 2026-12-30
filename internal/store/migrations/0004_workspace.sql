-- Workspace folders, notebooks, files, and full-copy versions (B1).

CREATE TABLE workspace_contents (
    content_hash bytea PRIMARY KEY,
    content      bytea NOT NULL,
    size_bytes   bigint NOT NULL CHECK (size_bytes >= 0)
);

CREATE TABLE workspace_objects (
    object_id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind            text NOT NULL CHECK (kind IN ('directories', 'notebooks', 'files')),
    parent_id       bigint REFERENCES workspace_objects (object_id) ON DELETE CASCADE,
    name            text NOT NULL,
    language        text NOT NULL DEFAULT '' CHECK (
        (kind = 'notebooks' AND language IN ('PYTHON', 'SQL', 'SCALA', 'R'))
        OR (kind <> 'notebooks' AND language = '')
    ),
    creator_id      bigint REFERENCES users (user_id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    modified_at     timestamptz NOT NULL DEFAULT now(),
    current_version integer NOT NULL DEFAULT 0 CHECK (current_version >= 0),
    CHECK ((parent_id IS NULL) = (name = '')),
    CHECK (parent_id IS NULL OR (char_length(name) BETWEEN 1 AND 255 AND name NOT IN ('.', '..') AND strpos(name, '/') = 0)),
    UNIQUE NULLS NOT DISTINCT (parent_id, name)
);

CREATE INDEX workspace_objects_parent ON workspace_objects (parent_id, name);
CREATE INDEX workspace_objects_kind_modified ON workspace_objects (kind, modified_at);

CREATE TABLE workspace_versions (
    object_id    bigint NOT NULL REFERENCES workspace_objects (object_id) ON DELETE CASCADE,
    version      integer NOT NULL CHECK (version > 0),
    content_hash bytea NOT NULL REFERENCES workspace_contents (content_hash),
    saved_by     bigint REFERENCES users (user_id),
    saved_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (object_id, version)
);

CREATE INDEX workspace_versions_hash ON workspace_versions (content_hash);
CREATE INDEX workspace_versions_saved_at ON workspace_versions (object_id, saved_at);

-- Register workspace object kinds and permission levels in A1's tables.
-- All three kinds share identical level names so access_rank inherits cleanly
-- from folders to notebooks and files.
INSERT INTO object_kinds VALUES
    ('directories', 'directory'),
    ('notebooks', 'notebook'),
    ('files', 'file');

INSERT INTO object_levels (kind, level, rank)
SELECT kind, level, rank
FROM (VALUES ('CAN_READ', 1), ('CAN_RUN', 2), ('CAN_EDIT', 3), ('CAN_MANAGE', 4)) AS l (level, rank),
     unnest(ARRAY['directories', 'notebooks', 'files']) AS kind;

-- Seed system roots: /, /Users, and /Shared (readable by everyone).
DO $$
DECLARE
    root_id   bigint;
    users_id  bigint;
    shared_id bigint;
BEGIN
    INSERT INTO workspace_objects (kind, parent_id, name)
    VALUES ('directories', NULL, '')
    RETURNING object_id INTO root_id;

    INSERT INTO objects (kind, id, parent_kind, parent_id)
    VALUES ('directories', root_id::text, NULL, NULL);

    INSERT INTO workspace_objects (kind, parent_id, name)
    VALUES ('directories', root_id, 'Users')
    RETURNING object_id INTO users_id;

    INSERT INTO objects (kind, id, parent_kind, parent_id)
    VALUES ('directories', users_id::text, 'directories', root_id::text);

    INSERT INTO workspace_objects (kind, parent_id, name)
    VALUES ('directories', root_id, 'Shared')
    RETURNING object_id INTO shared_id;

    INSERT INTO objects (kind, id, parent_kind, parent_id)
    VALUES ('directories', shared_id::text, 'directories', root_id::text);

    INSERT INTO object_grants (kind, id, level, group_id)
    SELECT 'directories', shared_id::text, 'CAN_READ', group_id
    FROM groups
    WHERE built_in = 'everyone';
END;
$$;
