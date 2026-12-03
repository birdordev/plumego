SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_read_budgets
    DROP CONSTRAINT cmp_operation_read_budgets_provider_check,
    ADD CONSTRAINT cmp_operation_read_budgets_provider_check
        CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs','redfish','kubernetes-site'));
