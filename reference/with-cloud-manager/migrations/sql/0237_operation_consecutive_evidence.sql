ALTER TABLE cmp_network_intents ADD COLUMN last_confirmation_attempt integer NOT NULL DEFAULT 0
    CHECK (last_confirmation_attempt>=0);

ALTER TABLE cmp_load_balancer_backend_detach_intents ADD COLUMN last_confirmation_attempt integer NOT NULL DEFAULT 0
    CHECK (last_confirmation_attempt>=0);
