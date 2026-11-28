SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_console_grants
    DROP CONSTRAINT cmp_console_grant_provider,
    ADD CONSTRAINT cmp_console_grant_provider CHECK (
        (provider IN ('openstack','tencent-cvm','alibaba-ecs','huawei-ecs')
            AND ssh_key_hash IS NULL AND status NOT IN ('key_sent','dispatch_unknown'))
        OR (provider='aws-ec2' AND ssh_key_hash IS NOT NULL AND octet_length(ssh_key_hash)=32 AND status<>'closed')
    ) NOT VALID;
