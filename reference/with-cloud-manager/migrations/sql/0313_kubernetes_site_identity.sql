SET LOCAL lock_timeout = '2s';

CREATE UNIQUE INDEX cmp_kubernetes_site_anchor
    ON cmp_cloud_accounts (tenant_id, split_part(remote_identity, ':', 2))
    WHERE provider='kubernetes-site' AND remote_identity IS NOT NULL;
