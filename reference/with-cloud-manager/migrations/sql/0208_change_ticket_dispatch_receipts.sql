SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_change_ticket_dispatch_receipts (
    operation_id text NOT NULL,
    stage text NOT NULL CHECK (stage IN ('first_dispatch','launch_replay')),
    source_revision bigint NOT NULL,
    authorized_at timestamptz NOT NULL,
    PRIMARY KEY (operation_id,stage),
    FOREIGN KEY (operation_id,source_revision) REFERENCES cmp_change_ticket_receipts
);

CREATE FUNCTION cmp_change_ticket_approval_revision(op cmp_instance_operations, checked_at timestamptz)
RETURNS bigint LANGUAGE sql VOLATILE AS $$
    SELECT receipt.source_revision
    FROM cmp_change_ticket_policies AS policy
    JOIN cmp_principals AS verifier ON (verifier.tenant_id,verifier.principal_id)=(policy.tenant_id,policy.verifier_id)
    JOIN cmp_memberships AS member ON (member.tenant_id,member.project_id,member.principal_id)=(policy.tenant_id,policy.project_id,policy.verifier_id)
    JOIN LATERAL (
        SELECT source_revision,decision,valid_until,verifier_revision,principal_revision
        FROM cmp_change_ticket_receipts WHERE operation_id=(op).operation_id
        ORDER BY source_revision DESC LIMIT 1
    ) AS receipt ON true
    WHERE (policy.tenant_id,policy.project_id,policy.revision)=((op).tenant_id,(op).project_id,(op).ticket_policy_revision)
        AND receipt.decision='approved' AND receipt.valid_until>checked_at
        AND member.active AND member.role='viewer' AND member.revision=receipt.verifier_revision
        AND verifier.active AND verifier.kind='service' AND verifier.ticket_auth_revision=receipt.principal_revision;
$$;

CREATE OR REPLACE FUNCTION cmp_change_ticket_valid(op cmp_instance_operations) RETURNS boolean LANGUAGE sql VOLATILE AS $$
    SELECT cmp_change_ticket_approval_revision(op,clock_timestamp()) IS NOT NULL;
$$;

CREATE FUNCTION cmp_authorize_change_ticket_transition(op cmp_instance_operations, dispatch_stage text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    checked_at timestamptz;
    approved_revision bigint;
BEGIN
    PERFORM 1 FROM cmp_change_ticket_policies AS policy
    JOIN cmp_principals AS verifier ON (verifier.tenant_id,verifier.principal_id)=(policy.tenant_id,policy.verifier_id)
    JOIN cmp_memberships AS member ON (member.tenant_id,member.project_id,member.principal_id)
        =(policy.tenant_id,policy.project_id,policy.verifier_id)
    WHERE (policy.tenant_id,policy.project_id,policy.revision)=(op.tenant_id,op.project_id,op.ticket_policy_revision)
    FOR SHARE OF member,verifier;
    checked_at := clock_timestamp();
    approved_revision := cmp_change_ticket_approval_revision(op,checked_at);
    IF approved_revision IS NULL THEN
        RAISE EXCEPTION 'current external change approval required' USING ERRCODE='PT409';
    END IF;
    IF dispatch_stage IS NOT NULL THEN
        INSERT INTO cmp_change_ticket_dispatch_receipts (operation_id,stage,source_revision,authorized_at)
        VALUES (op.operation_id,dispatch_stage,approved_revision,checked_at);
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_guard_change_ticket_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM cmp_authorize_change_ticket_transition(OLD,CASE WHEN NEW.status='applying' THEN 'first_dispatch' END);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_guard_change_ticket_creation_replay() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    op cmp_instance_operations;
BEGIN
    SELECT * INTO op FROM cmp_instance_operations
    WHERE operation_id=NEW.operation_id AND ticket_policy_revision IS NOT NULL FOR UPDATE;
    IF FOUND THEN
        PERFORM cmp_authorize_change_ticket_transition(op,'launch_replay');
    END IF;
    RETURN NEW;
END;
$$;
