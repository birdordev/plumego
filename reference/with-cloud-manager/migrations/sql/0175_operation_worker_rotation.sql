SET LOCAL lock_timeout = '2s';

CREATE SEQUENCE cmp_operation_worker_turn AS bigint;

CREATE TABLE cmp_operation_tenant_dispatch (
    tenant_id text PRIMARY KEY REFERENCES cmp_tenants ON DELETE CASCADE,
    last_turn bigint DEFAULT nextval('cmp_operation_worker_turn') CHECK (last_turn > 0)
);

CREATE FUNCTION cmp_register_operation_tenant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cmp_operation_tenant_dispatch(tenant_id,last_turn) VALUES (NEW.tenant_id,NULL);
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_register_operation_tenant AFTER INSERT ON cmp_tenants
    FOR EACH ROW EXECUTE FUNCTION cmp_register_operation_tenant();

INSERT INTO cmp_operation_tenant_dispatch(tenant_id,last_turn)
SELECT tenant_id,NULL FROM cmp_tenants;
