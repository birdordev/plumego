set -eu

: "${FLEET_PLAN:?}"
: "${FLEET_APPROVED_SHA256:?}"
: "${FLEET_KNOWN_HOSTS:?}"
: "${FLEET_BACKUP_SERVER:?}"
: "${FLEET_BACKUP_ROOT:?}"
: "${FLEET_ESCROW_ROOT:?}"

stamp=$(date -u +%Y%m%dT%H%M%SZ)
exec /usr/local/bin/k3s-fleet backup -plan "$FLEET_PLAN" -approve "$FLEET_APPROVED_SHA256" \
    -known-hosts "$FLEET_KNOWN_HOSTS" -nodes "$FLEET_BACKUP_SERVER" \
    -backup-dir "$FLEET_BACKUP_ROOT/$stamp" -escrow-token-out "$FLEET_ESCROW_ROOT/$stamp.token"
