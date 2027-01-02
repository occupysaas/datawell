-- Passwords and keys that people's code asks for (A2). Access is given for a whole group
-- of them, which the compatible API calls a scope.
CREATE TABLE secret_scopes (
    scope_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name     text NOT NULL
);
CREATE UNIQUE INDEX secret_scopes_name ON secret_scopes (lower(name));
CREATE TABLE secrets (
    scope_id   bigint NOT NULL REFERENCES secret_scopes ON DELETE CASCADE,
    name       text NOT NULL,
    value      bytea NOT NULL, -- encrypted by internal/sealed for this scope and name
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX secrets_name ON secrets (scope_id, lower(name));

INSERT INTO object_kinds VALUES ('secret-scopes', 'secret-scope');
INSERT INTO object_levels VALUES ('secret-scopes', 'READ', 1), ('secret-scopes', 'WRITE', 2), ('secret-scopes', 'MANAGE', 3);

-- The history says that a value was set, but never what it is.
CREATE FUNCTION audit_secret_scopes() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('secrets', 'secret_scopes', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.scope_id, 'name', OLD.name) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.scope_id, 'name', NEW.name) END, '{}', NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE ON secret_scopes
    FOR EACH ROW EXECUTE FUNCTION audit_secret_scopes();
CREATE FUNCTION audit_secrets() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('secrets', 'secrets', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.scope_id, 'name', OLD.name) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.scope_id, 'name', NEW.name) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY['value'] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON secrets
    FOR EACH ROW EXECUTE FUNCTION audit_secrets();
