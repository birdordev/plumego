\set ON_ERROR_STOP on
BEGIN;
CREATE SCHEMA plumego_database_ops;
CREATE TABLE plumego_database_ops.acl_receipts (
    operation_key text PRIMARY KEY CHECK (operation_key ~ '^[0-9a-f]{64}$')
);
REVOKE ALL ON SCHEMA plumego_database_ops FROM PUBLIC;
GRANT USAGE ON SCHEMA plumego_database_ops TO :"acl_operator";
GRANT SELECT, INSERT ON plumego_database_ops.acl_receipts TO :"acl_operator";
COMMIT;
