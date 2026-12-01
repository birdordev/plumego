CREATE TABLE cmp_asset_management_modes (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    mode text NOT NULL CHECK (mode IN ('observe','platform','external')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
    PRIMARY KEY (scope_id,external_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects
);
