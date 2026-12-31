-- Places that messages about jobs go to, and the messages that wait.
CREATE TABLE notification_destinations (
    destination_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name           text NOT NULL,
    type           text NOT NULL CHECK (type IN ('EMAIL', 'SLACK', 'WEBHOOK')),
    addresses      text[] NOT NULL DEFAULT '{}', -- for EMAIL
    secret         bytea, -- for the others: the address, name and password, encrypted by internal/sealed
    sign_in        boolean NOT NULL DEFAULT false, -- whether secret has a name and password
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((type = 'EMAIL') = (secret IS NULL)),
    CHECK ((type = 'EMAIL') = (cardinality(addresses) > 0))
);

-- One row for each message to one email address or destination.
CREATE TABLE notifications (
    notification_id uuid PRIMARY KEY DEFAULT gen_random_uuid(), -- the same for every try
    destination_id  uuid REFERENCES notification_destinations ON DELETE CASCADE, -- for SLACK and WEBHOOK
    address         text, -- an email address, which the job named itself (direct) or through these destinations
    direct          boolean NOT NULL DEFAULT false,
    through         uuid[] NOT NULL DEFAULT '{}',
    event           text NOT NULL,
    job_id          bigint NOT NULL,
    run_id          bigint NOT NULL,
    job_name        text NOT NULL,
    happened_at     timestamptz NOT NULL,
    run_path        text NOT NULL, -- the page of the run on this site, without the site's address
    job_path        text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    taken           integer NOT NULL DEFAULT 0, -- how often a server took it, so an earlier one notices
    tries           integer NOT NULL DEFAULT 0, -- how often sending began
    next_at         timestamptz NOT NULL DEFAULT now(), -- while a server has it, when another may take over
    done_at         timestamptz,
    problem         text NOT NULL DEFAULT '', -- of the last try, without addresses or answers
    CHECK ((destination_id IS NULL) = (address IS NOT NULL)),
    CHECK ((address IS NOT NULL) = (direct OR cardinality(through) > 0))
);
CREATE INDEX notifications_waiting ON notifications (next_at) WHERE done_at IS NULL;
CREATE INDEX notifications_done ON notifications (done_at) WHERE done_at IS NOT NULL;
CREATE INDEX notifications_destination ON notifications (destination_id, created_at);

CREATE FUNCTION audit_notification_destinations() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('notifications', 'notification_destinations', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.destination_id, 'name', OLD.name, 'type', OLD.type) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.destination_id, 'name', NEW.name, 'type', NEW.type) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[CASE WHEN OLD.secret IS DISTINCT FROM NEW.secret OR OLD.addresses IS DISTINCT FROM NEW.addresses THEN 'address' END]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON notification_destinations
    FOR EACH ROW EXECUTE FUNCTION audit_notification_destinations();
