-- When the message went out that it takes too long.
ALTER TABLE job_runs ADD COLUMN warned_at timestamptz;
ALTER TABLE job_steps ADD COLUMN warned_at timestamptz;
-- The server looks every second, and most of them have ended.
CREATE INDEX job_runs_going ON job_runs(id) WHERE ended IS NULL;
CREATE INDEX job_steps_going ON job_steps(run_id) WHERE ended IS NULL;
