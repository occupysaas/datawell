-- Ordinary files in the workspace, beside notebooks (J1). Their versions have no language.
ALTER TABLE workspace_objects
    DROP CONSTRAINT workspace_objects_kind_check,
    ADD CHECK (kind IN ('directories', 'notebooks', 'files')),
    ADD CHECK (kind <> 'files' OR name LIKE '%.py' OR name LIKE '%.sql'),
    ADD UNIQUE (object_id, kind);

-- Only files have a null language. Keep the language check for notebooks.
ALTER TABLE workspace_versions
    DROP CONSTRAINT workspace_versions_object_id_fkey,
    ALTER COLUMN language DROP NOT NULL,
    ADD COLUMN kind text GENERATED ALWAYS AS
        (CASE WHEN language IS NULL THEN 'files' ELSE 'notebooks' END) STORED,
    ADD FOREIGN KEY (object_id, kind) REFERENCES workspace_objects (object_id, kind) ON DELETE CASCADE;

INSERT INTO object_kinds VALUES ('files', 'file');
INSERT INTO object_levels (kind, level, rank)
SELECT 'files', level, rank FROM object_levels WHERE kind = 'notebooks';
