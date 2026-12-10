set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
store=/usr/local/lib/cloud-manager-k3s
work=/var/lib/cloud-manager-k3s-recovery
test ! -e "$store/owner"
test ! -e /var/lib/rancher/k3s
test "$(cat "$work/owner")" = "$2"
binary="$store/$3"
test -x "$binary"
shift 3
command -v nc >/dev/null
for endpoint in "$@"; do
    if nc -z -w 2 "$endpoint" 6443; then
        exit 1
    fi
done
umask 077
exec 9>"$work/lock"
flock -w 30 9
cat >"$work/config.yaml" <<CONFIG
data-dir: $work/data
token-file: $work/token
https-listen-port: 16443
bind-address: 127.0.0.1
write-kubeconfig: $work/kubeconfig
write-kubeconfig-mode: "0600"
disable-agent: true
egress-selector-mode: cluster
disable-scheduler: true
disable-cloud-controller: true
disable-helm-controller: true
secrets-encryption: true
disable-network-policy: true
disable:
  - coredns
  - traefik
  - local-storage
  - metrics-server
  - servicelb
  - snapshot-controller
etcd-s3: false
CONFIG
if [ ! -e "$work/reset-complete" ]; then
    test ! -e "$work/reset-started"
    touch "$work/reset-started"
    install -d -m 0700 "$work/data/server"
    install -m 0600 "$work/token" "$work/data/server/token"
    "$binary" server --config "$work/config.yaml" --cluster-reset --cluster-reset-restore-path "$work/snapshot" >&2
    touch "$work/reset-complete"
fi
if [ ! -e "$work/kubectl" ]; then
    ln -s "$binary" "$work/kubectl"
else
    test "$(readlink "$work/kubectl")" = "$binary"
fi
unit=/etc/systemd/system/cloud-manager-k3s-recovery.service
cat >"$work/service" <<UNIT
[Unit]
Description=Isolated k3s backup verification
Wants=network-online.target
After=network-online.target

[Service]
Type=notify
ExecStart=$binary server --config $work/config.yaml
KillMode=process
TimeoutStartSec=240s
UNIT
if [ -e "$unit" ]; then
    cmp -s "$work/service" "$unit"
else
    install -m 0644 "$work/service" "$unit"
fi
systemctl daemon-reload
systemctl start cloud-manager-k3s-recovery
