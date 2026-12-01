ALTER TABLE cmp_instance_power_management
    ADD COLUMN coverage text NOT NULL DEFAULT 'power'
        CHECK (coverage IN ('power','lifecycle'));
