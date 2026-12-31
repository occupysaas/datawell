-- Rights on catalogs, schemas and tables go to the history (C2).
CREATE FUNCTION audit_catalog_grants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('permissions', 'catalog_grants', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.securable_type || '/' || OLD.securable_id, 'level', OLD.privilege, 'user_id', OLD.user_id, 'group_id', OLD.group_id) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.securable_type || '/' || NEW.securable_id, 'level', NEW.privilege, 'user_id', NEW.user_id, 'group_id', NEW.group_id) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON catalog_grants
    FOR EACH ROW EXECUTE FUNCTION audit_catalog_grants();
-- Accounts that were removed before this keep no rights. The history says that
-- they were removed, and not this repair.
DELETE FROM catalog_grants WHERE user_id IN (SELECT user_id FROM users WHERE removed);
-- The catalog's programs call everyone by this name, so no other group can have it.
UPDATE groups SET name = left(name, 240) || ' (group ' || group_id || ')' WHERE lower(name) = 'account users';
ALTER TABLE groups DROP CONSTRAINT groups_reserved,
    ADD CONSTRAINT groups_reserved CHECK (lower(name) NOT IN ('admins', 'users', 'account users'));
