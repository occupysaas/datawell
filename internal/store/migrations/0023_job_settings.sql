CREATE TABLE job_settings (
    one       boolean PRIMARY KEY DEFAULT true CHECK (one),
    keep_days integer NOT NULL DEFAULT 60 CHECK (keep_days BETWEEN 7 AND 365) -- that runs stay after they ended
);
INSERT INTO job_settings DEFAULT VALUES;

CREATE FUNCTION audit_job_settings() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('jobs', 'job_settings', TG_OP,
            jsonb_build_object('id', 'jobs', 'keep_days', OLD.keep_days),
            jsonb_build_object('id', 'jobs', 'keep_days', NEW.keep_days), '{}', NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER UPDATE ON job_settings
    FOR EACH ROW EXECUTE FUNCTION audit_job_settings();
