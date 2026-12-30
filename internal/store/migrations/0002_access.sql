-- Service accounts, rights, and who may do what with each object.

-- An account with an application_id belongs to a program: it has no address or password.
-- A removed account stays for the history, and comes back if it is made again.
ALTER TABLE users
    ALTER email DROP NOT NULL,
    ADD application_id uuid UNIQUE,
    ADD external_id text,
    ADD removed boolean NOT NULL DEFAULT false,
    ADD CHECK ((application_id IS NULL) = (email IS NOT NULL)),
    ADD CHECK (application_id IS NULL OR password_hash = '' AND reset_hash IS NULL),
    ADD CHECK (NOT (removed AND active));
ALTER TABLE groups ADD external_id text;

-- A token that another one made ends with it, so revoking a leaked token is enough.
ALTER TABLE api_tokens
    ADD expires_at timestamptz,
    ADD made_by bigint REFERENCES api_tokens ON DELETE CASCADE,
    ADD created_by bigint REFERENCES users ON DELETE CASCADE;
CREATE INDEX api_tokens_made_by ON api_tokens (made_by) WHERE made_by IS NOT NULL;
CREATE INDEX api_tokens_created_by ON api_tokens (created_by) WHERE created_by IS NOT NULL;

-- Rights that aren't about one object. A group with some is a role.
CREATE TABLE entitlements (
    name     text NOT NULL CHECK (name IN ('workspace-access', 'databricks-sql-access', 'allow-cluster-create', 'allow-instance-pool-create')),
    user_id  bigint REFERENCES users ON DELETE CASCADE,
    group_id bigint REFERENCES groups ON DELETE CASCADE,
    CHECK (num_nonnulls(user_id, group_id) = 1),
    UNIQUE NULLS NOT DISTINCT (name, user_id, group_id)
);
CREATE INDEX entitlements_user ON entitlements (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX entitlements_group ON entitlements (group_id) WHERE group_id IS NOT NULL;
INSERT INTO entitlements (name, group_id)
    SELECT r.name, g.group_id FROM groups g, unnest(ARRAY['workspace-access', 'databricks-sql-access']) AS r (name) WHERE g.built_in = 'everyone';

CREATE FUNCTION entitled(person bigint, wanted text) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT FROM users u WHERE u.user_id = person AND u.active AND (u.administrator OR EXISTS (
        SELECT FROM entitlements e WHERE e.name = wanted
        AND (e.user_id = person OR e.group_id IN (SELECT group_id FROM group_people WHERE user_id = person)))))
$$;

-- Kinds of objects, with the names that the compatible API uses. Each item adds its own.
CREATE TABLE object_kinds (
    kind text PRIMARY KEY, -- in addresses, such as jobs
    type text NOT NULL     -- in answers, such as job
);
CREATE TABLE object_levels (
    kind  text NOT NULL REFERENCES object_kinds,
    level text NOT NULL,
    rank  integer NOT NULL CHECK (rank > 0), -- a higher one includes the lower ones
    PRIMARY KEY (kind, level),
    UNIQUE (kind, rank)
);
-- Whatever has permissions gets a row here in the transaction that creates it.
CREATE TABLE objects (
    kind        text NOT NULL REFERENCES object_kinds,
    id          text NOT NULL,
    parent_kind text,
    parent_id   text,
    PRIMARY KEY (kind, id),
    FOREIGN KEY (parent_kind, parent_id) REFERENCES objects,
    CHECK ((parent_kind IS NULL) = (parent_id IS NULL))
);
CREATE INDEX objects_parent ON objects (parent_kind, parent_id) WHERE parent_id IS NOT NULL;
CREATE TABLE object_grants (
    kind     text NOT NULL,
    id       text NOT NULL,
    level    text NOT NULL,
    user_id  bigint REFERENCES users ON DELETE CASCADE,
    group_id bigint REFERENCES groups ON DELETE CASCADE,
    FOREIGN KEY (kind, id) REFERENCES objects ON DELETE CASCADE,
    FOREIGN KEY (kind, level) REFERENCES object_levels,
    CHECK (num_nonnulls(user_id, group_id) = 1),
    UNIQUE NULLS NOT DISTINCT (kind, id, user_id, group_id)
);
CREATE INDEX object_grants_user ON object_grants (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX object_grants_group ON object_grants (group_id) WHERE group_id IS NOT NULL;

-- An object and everything above it.
CREATE FUNCTION object_and_parents(object_kind text, object_id text)
RETURNS TABLE (kind text, id text) LANGUAGE sql STABLE AS $$
    WITH RECURSIVE up AS (
        SELECT o.kind, o.id, o.parent_kind, o.parent_id FROM objects o WHERE o.kind = object_kind AND o.id = object_id
        UNION
        SELECT o.kind, o.id, o.parent_kind, o.parent_id FROM objects o JOIN up ON o.kind = up.parent_kind AND o.id = up.parent_id
    )
    SELECT up.kind, up.id FROM up
$$;

-- What someone may do with an object: the rank of their best level, or 0 for nothing.
-- This is the only place that decides it. Lists use it in their WHERE.
CREATE FUNCTION access_rank(person bigint, object_kind text, object_id text) RETURNS integer LANGUAGE sql STABLE AS $$
    WITH up AS MATERIALIZED (SELECT * FROM object_and_parents(object_kind, object_id))
    SELECT coalesce(max(l.rank), 0) FROM users u, object_levels l
    WHERE u.user_id = person AND u.active AND l.kind = object_kind AND EXISTS (SELECT FROM up)
      AND (u.administrator OR EXISTS (
        SELECT FROM up JOIN object_grants g ON g.kind = up.kind AND g.id = up.id
        WHERE g.level = l.level
          AND (g.user_id = person OR g.group_id IN (SELECT group_id FROM group_people WHERE user_id = person))))
$$;

-- Who may use API tokens. It starts with everyone.
INSERT INTO object_kinds VALUES ('authorization', 'tokens');
INSERT INTO object_levels VALUES ('authorization', 'CAN_USE', 1), ('authorization', 'CAN_MANAGE', 2);
INSERT INTO objects (kind, id) VALUES ('authorization', 'tokens');
INSERT INTO object_grants (kind, id, level, group_id)
    SELECT 'authorization', 'tokens', 'CAN_USE', group_id FROM groups WHERE built_in = 'everyone';

-- The history of who changed which rule.
CREATE FUNCTION audit_object_grants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('permissions', 'object_grants', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.kind || '/' || OLD.id, 'level', OLD.level, 'user_id', OLD.user_id, 'group_id', OLD.group_id) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.kind || '/' || NEW.id, 'level', NEW.level, 'user_id', NEW.user_id, 'group_id', NEW.group_id) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON object_grants
    FOR EACH ROW EXECUTE FUNCTION audit_object_grants();

CREATE FUNCTION audit_entitlements() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('permissions', 'entitlements', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.name, 'user_id', OLD.user_id, 'group_id', OLD.group_id) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.name, 'user_id', NEW.user_id, 'group_id', NEW.group_id) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON entitlements
    FOR EACH ROW EXECUTE FUNCTION audit_entitlements();

-- The compatible API calls the built-in groups by these names.
UPDATE groups SET name = left(name, 240) || ' (group ' || group_id || ')' WHERE lower(name) IN ('admins', 'users');
ALTER TABLE groups ADD CONSTRAINT groups_reserved CHECK (lower(name) NOT IN ('admins', 'users'));
CREATE FUNCTION group_name(g groups) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE g.built_in WHEN 'everyone' THEN 'users' WHEN 'administrators' THEN 'admins' ELSE g.name END
$$;
