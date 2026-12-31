-- Python packages (K3): where they come from, which are allowed, and what clusters have.
CREATE TABLE library_settings (
    one            boolean PRIMARY KEY DEFAULT true CHECK (one),
    url            text NOT NULL DEFAULT '', -- of the only source. Empty means PyPI.
    secret         bytea, -- its name and password, encrypted by internal/sealed for this url
    hosts          text[] NOT NULL DEFAULT '{}', -- where a source's files are, besides its own host
    min_age_days   integer NOT NULL DEFAULT 7 CHECK (min_age_days BETWEEN 0 AND 365), -- of versions from PyPI
    only_approved  boolean NOT NULL DEFAULT false,
    refuse_marked  boolean NOT NULL DEFAULT false, -- packages whose licence somebody has to look at
    CHECK (secret IS NULL OR url <> '')
);
INSERT INTO library_settings DEFAULT VALUES;

-- What administrators decided about single packages, by the name in its compared form.
CREATE TABLE library_names (
    name     text PRIMARY KEY,
    approved boolean NOT NULL DEFAULT false, -- people may ask for it
    accepted boolean NOT NULL DEFAULT false, -- its licence is fine here
    CHECK (approved OR accepted)
);

-- The exact packages for what was asked for. A row never changes, so the same names
-- give the same packages next year.
CREATE TABLE library_lists (
    list_id    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    digest     bytea NOT NULL UNIQUE, -- SHA-256 of the next three, which can be too long for an index
    url        text NOT NULL, -- the source
    target     text NOT NULL, -- the Python and the system that they are for
    asked      text[] NOT NULL, -- in order
    packages   jsonb NOT NULL, -- names, versions and checksums
    licences   jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE cluster_libraries (
    cluster_id text NOT NULL REFERENCES clusters ON DELETE CASCADE,
    name       text NOT NULL,
    asked      text NOT NULL, -- with the version, such as pandas>=2,<3
    worked     text NOT NULL DEFAULT '', -- what was asked for when it last worked. It stands in while asked fails.
    present    boolean NOT NULL DEFAULT false, -- whether the environment has what worked
    run        integer NOT NULL, -- the environment that status is about
    status     text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'RESOLVING', 'INSTALLING', 'INSTALLED', 'FAILED')),
    message    text NOT NULL DEFAULT '',
    refused    boolean NOT NULL DEFAULT false, -- the rules forbid it, so the others go on without it
    removed    boolean NOT NULL DEFAULT false, -- it goes when the cluster starts again
    PRIMARY KEY (cluster_id, name)
);
ALTER TABLE clusters
    ADD library_list   uuid REFERENCES library_lists, -- the last that worked
    ADD library_folder text NOT NULL DEFAULT '', -- where the environment has it
    ADD library_run    integer NOT NULL DEFAULT 0, -- and which environment that is
    ADD library_turn   bigint NOT NULL DEFAULT 0, -- grows with each change and each try. An earlier try counts no more.
    ADD library_next   timestamptz; -- when a server has to look. Empty if there is nothing to do.
CREATE INDEX clusters_library_next ON clusters (library_next) WHERE library_next IS NOT NULL;

-- Whoever chooses packages can run code with the rights of the person who uses the
-- cluster. So another person doesn't get those that somebody chose before.
CREATE FUNCTION forget_cluster_libraries() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM cluster_libraries WHERE cluster_id = NEW.cluster_id;
    NEW.library_list := NULL;
    NEW.library_folder := '';
    NEW.library_turn := OLD.library_turn + 1;
    NEW.library_next := NULL;
    RETURN NEW;
END;
$$;
CREATE TRIGGER forget_libraries BEFORE UPDATE ON clusters
    FOR EACH ROW WHEN (OLD.person IS DISTINCT FROM NEW.person) EXECUTE FUNCTION forget_cluster_libraries();

CREATE FUNCTION audit_library_settings() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('libraries', 'library_settings', TG_OP,
            jsonb_build_object('id', 'libraries', 'url', OLD.url, 'hosts', OLD.hosts, 'min_age_days', OLD.min_age_days, 'only_approved', OLD.only_approved, 'refuse_marked', OLD.refuse_marked),
            jsonb_build_object('id', 'libraries', 'url', NEW.url, 'hosts', NEW.hosts, 'min_age_days', NEW.min_age_days, 'only_approved', NEW.only_approved, 'refuse_marked', NEW.refuse_marked),
            ARRAY[CASE WHEN OLD.secret IS DISTINCT FROM NEW.secret THEN 'sign_in' END]::text[], NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER UPDATE ON library_settings
    FOR EACH ROW EXECUTE FUNCTION audit_library_settings();

CREATE FUNCTION audit_library_names() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nullif(current_setting('datawell.origin', true), '') IS NOT NULL THEN
        PERFORM append_audit('libraries', 'library_names', TG_OP,
            CASE WHEN TG_OP <> 'INSERT' THEN jsonb_build_object('id', OLD.name, 'name', OLD.name, 'approved', OLD.approved, 'accepted', OLD.accepted) END,
            CASE WHEN TG_OP <> 'DELETE' THEN jsonb_build_object('id', NEW.name, 'name', NEW.name, 'approved', NEW.approved, 'accepted', NEW.accepted) END,
            CASE WHEN TG_OP = 'UPDATE' THEN ARRAY[]::text[] END, NULL);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER record_change AFTER INSERT OR DELETE OR UPDATE ON library_names
    FOR EACH ROW EXECUTE FUNCTION audit_library_names();
