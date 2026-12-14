WITH input AS (
    SELECT minute,date_trunc('day',minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS day,rule,blocks
    FROM jsonb_to_recordset($5::jsonb) AS items(minute timestamptz,rule text,blocks bigint)
), touch AS (
    SELECT DISTINCT day FROM input
), choices AS (
    SELECT day,rule,bool_or(existing) AS existing FROM (
        SELECT input.day,input.rule,false AS existing FROM input
        UNION ALL
        SELECT known.at,known.rule,true FROM cmp_local_website_gateway_rule_counts known JOIN touch ON known.at=touch.day
        WHERE (known.tenant_id,known.project_id,known.connector_id,known.site_id)=($1,$2,$3,$4) AND known.daily
    ) labels GROUP BY day,rule
), bounded AS (
    SELECT day,rule,row_number() OVER (PARTITION BY day ORDER BY existing DESC,rule COLLATE "C") AS priority FROM choices
), accepted AS (
    SELECT input.* FROM input JOIN bounded USING(day,rule) WHERE bounded.priority<=$6
)
INSERT INTO cmp_local_website_gateway_rule_counts AS current
    (tenant_id,project_id,connector_id,site_id,daily,at,rule,blocks)
SELECT $1,$2,$3,$4,rollup.daily,rollup.at,accepted.rule,SUM(accepted.blocks)::bigint
FROM accepted CROSS JOIN LATERAL (VALUES (false,accepted.minute),(true,accepted.day)) rollup(daily,at)
GROUP BY rollup.daily,rollup.at,accepted.rule
ORDER BY rollup.daily,rollup.at,accepted.rule
ON CONFLICT (tenant_id,project_id,connector_id,site_id,daily,at,rule) DO UPDATE
SET blocks=current.blocks+EXCLUDED.blocks;
