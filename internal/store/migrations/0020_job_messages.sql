ALTER TABLE notifications ADD COLUMN step text NOT NULL DEFAULT '';
CREATE INDEX notifications_run ON notifications(run_id);

CREATE TABLE job_message_failures (
    run_id bigint NOT NULL REFERENCES job_runs ON DELETE CASCADE,
    step text NOT NULL,
    event text NOT NULL,
    happened_at timestamptz NOT NULL,
    address text NOT NULL,
    destination_id uuid
);
CREATE INDEX job_message_failures_run ON job_message_failures(run_id);
