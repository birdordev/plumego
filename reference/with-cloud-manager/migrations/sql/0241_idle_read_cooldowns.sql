CREATE TABLE cmp_idle_read_cooldowns (
    provider text NOT NULL CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')),
    remote_identity text NOT NULL CHECK (remote_identity<>''),
    cooldown_until timestamptz NOT NULL,
    PRIMARY KEY (provider,remote_identity),
    FOREIGN KEY (provider,remote_identity) REFERENCES cmp_cloud_accounts(provider,remote_identity) ON DELETE CASCADE
);
