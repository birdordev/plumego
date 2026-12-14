package delivery

import (
	"context"
	"fmt"
)

func (s Store) registerAlertOnly(ctx context.Context, dest Destination, channel string) error {
	args := []any{dest.id, dest.tenant, dest.project, dest.endpointHash[:]}
	var column, value, groupCondition, channelCondition string
	if dest.alertGroup != "" {
		column, value = ",alert_group_id", ",$5"
		groupCondition = " AND EXISTS (SELECT FROM cmp_project_alert_groups WHERE (tenant_id,project_id,group_id)=($2,$3,$5))"
		args = append(args, dest.alertGroup)
	}
	if channel != "" {
		parameter := fmt.Sprintf("$%d", len(args)+1)
		column += ",alert_chat_channel"
		value += "," + parameter
		channelCondition = " AND existing.alert_chat_channel=EXCLUDED.alert_chat_channel"
		args = append(args, channel)
	}
	var id string
	err := s.db.QueryRowContext(ctx, `INSERT INTO cmp_operation_event_sinks AS existing
		(sink_id,tenant_id,project_id,endpoint_hash,include_alerts,alert_mail_only`+column+`)
		SELECT $1,tenant_id,project_id,$4,true,true`+value+` FROM cmp_projects WHERE (tenant_id,project_id)=($2,$3)`+groupCondition+`
		ON CONFLICT (sink_id) DO UPDATE SET enabled=true
		WHERE existing.alert_mail_only AND
		    (existing.tenant_id,existing.project_id,existing.endpoint_hash)=(EXCLUDED.tenant_id,EXCLUDED.project_id,EXCLUDED.endpoint_hash)`+channelCondition+`
		RETURNING sink_id`, args...).Scan(&id)
	return bindingError(err)
}
