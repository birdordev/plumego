set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
store=/usr/local/lib/cloud-manager-k3s
test ! -e "$store/owner"
test ! -e /var/lib/rancher/k3s
test ! -e /etc/rancher/k3s/config.yaml
if systemctl cat k3s.service >/dev/null 2>&1; then exit 1; fi
if systemctl cat k3s-agent.service >/dev/null 2>&1; then exit 1; fi
if systemctl cat cloud-manager-k3s.service >/dev/null 2>&1; then exit 1; fi
command -v nc >/dev/null
shift
owner=$1
kind=$2
sha=$3
shift 3
for endpoint in "$@"; do
    if nc -z -w 2 "$endpoint" 6443; then
        exit 1
    fi
done
umask 077
work=/var/lib/cloud-manager-k3s-recovery
install -d -m 0700 "$work"
exec 9>"$work/lock"
flock -w 30 9
if [ -e "$work/owner" ]; then
    test "$(cat "$work/owner")" = "$owner"
else
    test ! -e "$work/data"
    printf '%s\n' "$owner" >"$work/owner"
fi
case "$kind" in
    snapshot|token) ;;
    *) exit 1 ;;
esac
tmp=$(mktemp "$work/.input.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
cat >"$tmp"
test -s "$tmp"
if [ "$kind" = snapshot ]; then
    test "$(sha256sum "$tmp" | cut -d" " -f1)" = "$sha"
fi
if [ -e "$work/$kind" ]; then
    cmp -s "$tmp" "$work/$kind"
else
    mv -fT -- "$tmp" "$work/$kind"
fi
