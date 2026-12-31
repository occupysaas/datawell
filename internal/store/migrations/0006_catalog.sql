-- Catalog permissions and reserved addresses for Unity Catalog (C1).

-- Service accounts use <application_id>@service.invalid in the catalog, and
-- DataWell itself uses datawell@service.invalid; Unity Catalog's bootstrap
-- account is "admin". No ordinary account may use those addresses.
ALTER TABLE users ADD CONSTRAINT users_email_not_reserved
    CHECK (email IS NULL OR (lower(email::text) NOT LIKE '%@service.invalid' AND lower(email::text) <> 'admin'));

-- Permissions for catalog objects. C1 creates the table and reads it when
-- Unity Catalog asks; C2 adds the operations that change it.
CREATE TABLE catalog_grants (
    securable_type text NOT NULL CHECK (securable_type IN ('metastore', 'catalog', 'schema', 'table', 'external_location', 'credential')),
    securable_id   text NOT NULL, -- Unity Catalog UUID, or 'metastore'
    privilege      text NOT NULL CHECK (privilege IN (
        'CREATE_CATALOG', 'USE_CATALOG',
        'CREATE_SCHEMA', 'USE_SCHEMA',
        'CREATE_TABLE', 'SELECT', 'MODIFY',
        'CREATE_EXTERNAL_LOCATION', 'CREATE_STORAGE_CREDENTIAL',
        'CREATE_EXTERNAL_TABLE', 'CREATE_MANAGED_STORAGE',
        'READ_FILES', 'WRITE_FILES',
        'BROWSE', 'MANAGE', 'READ_METADATA',
        'ALL_PRIVILEGES'
    )),
    user_id        bigint REFERENCES users ON DELETE CASCADE,
    group_id       bigint REFERENCES groups ON DELETE CASCADE,
    CHECK (num_nonnulls(user_id, group_id) = 1),
    UNIQUE NULLS NOT DISTINCT (securable_type, securable_id, privilege, user_id, group_id)
);
CREATE INDEX catalog_grants_user ON catalog_grants (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX catalog_grants_group ON catalog_grants (group_id) WHERE group_id IS NOT NULL;
CREATE INDEX catalog_grants_target ON catalog_grants (securable_type, securable_id);
