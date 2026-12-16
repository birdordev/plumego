-- Run in the managed cluster's postgres database as the site DBA.
-- Supply the connector database role with psql -v role_operator=...
\set ON_ERROR_STOP on
BEGIN;
CREATE SCHEMA plumego_role_ops;
CREATE TABLE plumego_role_ops.membership_receipts (
    operation_key text PRIMARY KEY CHECK (operation_key ~ '^[0-9a-f]{64}$')
);
REVOKE ALL ON SCHEMA plumego_role_ops FROM PUBLIC;
GRANT USAGE ON SCHEMA plumego_role_ops TO :"role_operator";
GRANT SELECT, INSERT ON plumego_role_ops.membership_receipts TO :"role_operator";
COMMIT;
