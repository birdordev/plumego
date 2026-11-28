package identity

import (
	"context"
	"time"
)

type IdentityInstallEvent struct {
	ID            int64     `json:"id,string"`
	Action        string    `json:"action"`
	SubjectID     string    `json:"subject_id"`
	Principal     string    `json:"principal"`
	DBActor       string    `json:"db_actor"`
	RecordedAt    time.Time `json:"recorded_at"`
	StateRevision int64     `json:"state_revision,string,omitempty"`
	Active        *bool     `json:"active,omitempty"`
}

type IdentityInstallHistory struct {
	Items     []IdentityInstallEvent `json:"items"`
	NextAfter int64                  `json:"next_after,string,omitempty"`
}

func (s IdentityInstaller) History(ctx context.Context, tenant string, after int64, limit int) (IdentityInstallHistory, error) {
	if !accountIdentifier.MatchString(tenant) || after < 0 || limit < 1 || limit > 100 {
		return IdentityInstallHistory{}, ErrIdentityInstallInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT event_id,action,subject_id,principal_id,db_actor,recorded_at,state_revision,active
		FROM cmp_identity_install_records WHERE tenant_id=$1 AND event_id>$2 ORDER BY event_id LIMIT $3`,
		tenant, after, limit+1)
	if err != nil {
		return IdentityInstallHistory{}, err
	}
	defer func() { _ = rows.Close() }()
	result := IdentityInstallHistory{Items: make([]IdentityInstallEvent, 0, limit)}
	for rows.Next() {
		if len(result.Items) == limit {
			result.NextAfter = result.Items[limit-1].ID
			break
		}
		var event IdentityInstallEvent
		if err := rows.Scan(&event.ID, &event.Action, &event.SubjectID, &event.Principal, &event.DBActor,
			&event.RecordedAt, &event.StateRevision, &event.Active); err != nil {
			return IdentityInstallHistory{}, err
		}
		result.Items = append(result.Items, event)
	}
	return result, rows.Err()
}
