package nativeconsole

import (
	"context"
	"database/sql"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type VNCTarget struct {
	OwnershipRevision int64
	Binding           identity.CloudAccountBinding
}

// VNCRequestTarget read-only validates the browser identity and instance ownership for the app to look up the current private configuration.
func (s Store) VNCRequestTarget(ctx context.Context, token string, scope identity.Scope, req Request) (VNCTarget, error) {
	if !identifier.MatchString(req.Account) || !identifier.MatchString(req.Region) ||
		(!instanceID.MatchString(req.AssetID) && !tencentInstanceID.MatchString(req.AssetID) && !alibabaInstanceID.MatchString(req.AssetID)) {
		return VNCTarget{}, ErrInvalid
	}
	var result VNCTarget
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := authorize(ctx, tx, token, scope, identity.Execute)
		if err != nil {
			return err
		}
		if _, ok := identity.BrowserSessionFromContext(ctx); !ok {
			return identity.ErrForbidden
		}
		target, err := inventory.ResolveMutationPreview(ctx, tx, actor, req.Account, req.Region, req.AssetID, provider.Instance)
		if err != nil {
			return err
		}
		if !SupportsVNC(target.Provider) {
			return ErrUnsupported
		}
		if _, err := grantKeyHash(ctx, target.Provider, req); err != nil {
			return err
		}
		if err := authorizeConsoleManagement(ctx, tx, target, req.AssetID); err != nil {
			return err
		}
		result.OwnershipRevision = target.OwnershipRevision
		result.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, scope.Tenant, req.Account)
		return err
	})
	if err != nil {
		return VNCTarget{}, err
	}
	return result, nil
}

// VNCClaimTarget validates the approved grant and keeps its single-use consumption opportunity.
func (s Store) VNCClaimTarget(ctx context.Context, scope identity.Scope, id string) (Session, error) {
	if !instanceID.MatchString(id) {
		return Session{}, ErrInvalid
	}
	var session Session
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		rec, err := sessionRecord(ctx, tx, scope, id, sessionAccess{vnc: true, status: "approved"})
		if err != nil {
			return err
		}
		session.Grant = rec.Grant
		session.Binding, err = grantBinding(ctx, tx, scope, rec)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return session, nil
}
