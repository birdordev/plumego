set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
umask 077
store=/usr/local/lib/cloud-manager-k3s
exec 9>"$store/lock"
flock -w 30 9
test -x "$store/$2"
if [ -e "$store/owner" ]; then
    test "$(cat "$store/owner")" = "$3"
else
    test ! -e /etc/rancher/k3s/config.yaml
    test ! -e /etc/rancher/k3s/config.yaml.d
    test ! -e /var/lib/rancher/k3s
    test ! -e /etc/systemd/system/k3s.service
    test ! -e /etc/systemd/system/k3s-agent.service
    if systemctl cat k3s.service >/dev/null 2>&1; then exit 1; fi
    if systemctl cat k3s-agent.service >/dev/null 2>&1; then exit 1; fi
    printf '%s\n' "$3" >"$store/owner.tmp"
    mv -fT -- "$store/owner.tmp" "$store/owner"
fi
service=cloud-manager-k3s
test ! -e /etc/rancher/k3s/config.yaml
test ! -e /etc/rancher/k3s/config.yaml.d
install -d -m 0700 /etc/cloud-manager/k3s
tmp=$(mktemp /etc/cloud-manager/k3s/token.XXXXXXXX)
trap 'rm -f -- "$tmp"' EXIT
cat >"$tmp"
test -s "$tmp"
if [ -e /etc/cloud-manager/k3s/token ]; then
    cmp -s "$tmp" /etc/cloud-manager/k3s/token
else
    mv -fT -- "$tmp" /etc/cloud-manager/k3s/token
fi
if [ -e "$store/active" ]; then
    test "$(readlink "$store/active")" = "$store/$2"
else
    ln -s -- "$store/$2" "$store/active"
fi
if [ -e "$store/kubectl" ]; then
    test "$(readlink "$store/kubectl")" = active
else
    ln -s active "$store/kubectl"
fi
printf '%s\n' "$4" >"$store/config.tmp"
if [ -e /etc/cloud-manager/k3s/config.yaml ]; then
    cmp -s "$store/config.tmp" /etc/cloud-manager/k3s/config.yaml
    rm -- "$store/config.tmp"
else
    mv -fT -- "$store/config.tmp" /etc/cloud-manager/k3s/config.yaml
fi
cat >"$store/service.tmp" <<UNIT
[Unit]
Description=Cloud Manager k3s
Wants=network-online.target
After=network-online.target

[Service]
Type=notify
ExecStart=$store/active $5 --config /etc/cloud-manager/k3s/config.yaml
KillMode=process
Delegate=yes
Restart=on-failure
RestartSec=5s
TimeoutStartSec=240s

[Install]
WantedBy=multi-user.target
UNIT
if [ -e "/etc/systemd/system/$service.service" ]; then
    cmp -s "$store/service.tmp" "/etc/systemd/system/$service.service"
    rm -- "$store/service.tmp"
else
    install -m 0644 "$store/service.tmp" "/etc/systemd/system/$service.service"
    rm -- "$store/service.tmp"
fi
systemctl daemon-reload
systemctl enable --now "$service" >/dev/null
