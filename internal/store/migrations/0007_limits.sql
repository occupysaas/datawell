-- Stopping idle clusters, and a queue for when the server is full (K2).
ALTER TABLE clusters
    ADD idle_minutes  integer CHECK (idle_minutes = 0 OR idle_minutes BETWEEN 10 AND 43200), -- 0 means never. Empty means the server's default.
    ADD used_at       timestamptz NOT NULL DEFAULT now(), -- renewed every minute while something runs
    ADD waiting_since timestamptz, -- empty if it doesn't wait for room
    ADD waits_first   boolean NOT NULL DEFAULT false, -- it had room and starts again
    DROP CONSTRAINT clusters_ended_check,
    ADD CONSTRAINT clusters_ended_check CHECK (ended IN ('', 'lost', 'account', 'idle', 'room', 'queue', 'rights', 'size'));
CREATE INDEX clusters_waiting ON clusters (waits_first DESC, waiting_since, cluster_id) WHERE wanted AND waiting_since IS NOT NULL;
