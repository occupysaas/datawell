-- Jobs (J1). What one does is in settings, as the compatible API has it, checked before it gets here.
CREATE TABLE jobs (
    job_id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text NOT NULL,
    settings   json NOT NULL, -- without the account, which is in run_as
    run_as     bigint NOT NULL REFERENCES users, -- whose rights its steps have
    creator    bigint NOT NULL REFERENCES users,
    created_at timestamptz NOT NULL DEFAULT now(),
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX jobs_name ON jobs (lower(name));
CREATE INDEX jobs_run_as ON jobs (run_as);

-- What the job's account confirmed: these versions, and later ones that it saves itself.
CREATE TABLE job_sources (
    job_id    bigint NOT NULL REFERENCES jobs ON DELETE CASCADE,
    task_key  text NOT NULL,
    kind      text NOT NULL CHECK (kind IN ('notebooks', 'files', 'queries')),
    object_id text NOT NULL,
    version   integer NOT NULL,
    PRIMARY KEY (job_id, task_key)
);

INSERT INTO object_kinds VALUES ('jobs', 'job');
INSERT INTO object_levels VALUES ('jobs', 'CAN_VIEW', 1), ('jobs', 'CAN_MANAGE_RUN', 2), ('jobs', 'CAN_MANAGE', 3), ('jobs', 'IS_OWNER', 4);

-- The history says that the settings changed, but not to what: parameters can hold anything.
CREATE FUNCTION audit_jobs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('jobs', 'jobs', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.job_id, 'name', OLD.name, 'run_as', OLD.run_as) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.job_id, 'name', NEW.name, 'run_as', NEW.run_as) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[CASE WHEN OLD.settings::text <> NEW.settings::text THEN 'settings' END]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON jobs
    FOR EACH ROW EXECUTE FUNCTION audit_jobs();
