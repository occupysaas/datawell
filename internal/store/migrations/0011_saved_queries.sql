-- Saved queries (Q2). Sharing one gives its text, never rows of a table.
CREATE TABLE queries (
    query_id     text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    name         text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 255),
    description  text NOT NULL DEFAULT '',
    sql          text NOT NULL DEFAULT '',
    warehouse_id text NOT NULL DEFAULT '', -- which may be gone by now
    catalog      text NOT NULL DEFAULT '',
    schema       text NOT NULL DEFAULT '',
    auto_limit   boolean NOT NULL DEFAULT false,
    tags         text[] NOT NULL DEFAULT '{}',
    parameters   json NOT NULL DEFAULT '[]', -- as the compatible API has them
    owner        bigint NOT NULL REFERENCES users,
    modifier     bigint NOT NULL REFERENCES users,
    version      integer NOT NULL DEFAULT 1, -- so that nobody saves over what they haven't seen
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    trashed_at   timestamptz -- deleted for good 30 days later
);
CREATE INDEX queries_owner ON queries (owner);
CREATE INDEX queries_trashed ON queries (trashed_at) WHERE trashed_at IS NOT NULL;

INSERT INTO object_kinds VALUES ('queries', 'query');
INSERT INTO object_levels VALUES ('queries', 'CAN_READ', 1), ('queries', 'CAN_RUN', 2), ('queries', 'CAN_EDIT', 3), ('queries', 'CAN_MANAGE', 4);

-- The history says that the text changed, but not to what.
CREATE FUNCTION audit_queries() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('sql', 'queries', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.query_id, 'name', OLD.name, 'owner', OLD.owner, 'trashed', OLD.trashed_at IS NOT NULL) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.query_id, 'name', NEW.name, 'owner', NEW.owner, 'trashed', NEW.trashed_at IS NOT NULL) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[CASE WHEN OLD.sql <> NEW.sql THEN 'text' END]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON queries
    FOR EACH ROW EXECUTE FUNCTION audit_queries();
