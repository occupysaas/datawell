ALTER TABLE jobs ADD COLUMN next_at timestamptz; -- when it starts by itself, if it does
CREATE INDEX jobs_next ON jobs(next_at) WHERE next_at IS NOT NULL;
ALTER TABLE job_runs ADD COLUMN due_at timestamptz, -- of a run that started by itself
    ADD COLUMN schedule json; -- what started it, if that was a schedule and not an interval
