set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
store=/usr/local/lib/cloud-manager-k3s
test -x "$store/active"
umask 077
work=$(mktemp -d /var/lib/rancher/k3s/server/db/.fleet-backup.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
"$store/active" etcd-snapshot save --config /etc/cloud-manager/k3s/config.yaml --name cm-fleet --etcd-snapshot-dir "$work" --etcd-s3=false >&2
set -- "$work"/cm-fleet-*
test "$#" = 1
test -f "$1"
test ! -L "$1"
exec_status=0
cat -- "$1" || exec_status=$?
exit "$exec_status"
