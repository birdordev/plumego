SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_read_budgets
    DROP CONSTRAINT cmp_inventory_read_budgets_provider_check,
    ADD CONSTRAINT cmp_inventory_read_budgets_provider_check
        CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs','aws-ec2','openstack','vmware-vsphere','redfish','kubernetes-site'));

ALTER TABLE cmp_cloud_read_budgets
    DROP CONSTRAINT cmp_cloud_read_budgets_provider_check,
    ADD CONSTRAINT cmp_cloud_read_budgets_provider_check
        CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs','aws-ec2','openstack','vmware-vsphere','redfish','kubernetes-site'));
