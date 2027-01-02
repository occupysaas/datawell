ALTER TABLE jobs ADD COLUMN taken_over timestamptz;
ALTER TABLE job_runs ADD COLUMN repair bigint NOT NULL DEFAULT 0,
    ADD COLUMN repaired_at timestamptz,
    ADD COLUMN active_since timestamptz;
UPDATE job_runs SET active_since=started WHERE phase='RUNNING';

ALTER TABLE job_steps DROP CONSTRAINT job_steps_run_id_key_key,
    ADD COLUMN repair bigint NOT NULL DEFAULT 0,
    ADD COLUMN attempt integer NOT NULL DEFAULT 0,
    ADD COLUMN ready_at timestamptz,
    ADD COLUMN environment text, -- where its Python runs
    ADD COLUMN statement text, -- its SQL, see statements. Another try waits until that has ended
    ADD COLUMN replace_environment boolean NOT NULL DEFAULT false,
    ADD UNIQUE(run_id,key,repair,attempt);

CREATE TABLE job_history_entries (
    run_id bigint REFERENCES job_runs ON DELETE CASCADE,
    repair bigint,
    started timestamptz NOT NULL,
    ended timestamptz NOT NULL,
    phase text NOT NULL,
    result text NOT NULL,
    message text NOT NULL,
    PRIMARY KEY(run_id,repair)
);
