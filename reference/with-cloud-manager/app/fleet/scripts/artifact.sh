set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
umask 077
install -d -m 0700 /usr/local/lib/cloud-manager-k3s
cd /usr/local/lib/cloud-manager-k3s
exec 9>lock
flock -w 20 9
tmp=$(mktemp "./stage.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
cat >"$tmp"
test "$(sha256sum "$tmp" | cut -d" " -f1)" = "$2"
chmod 0700 "$tmp"
test "$("$tmp" --version | sed -n '1s/^[^ ]* version \([^ ]*\).*/\1/p')" = "$3"
mv -fT -- "$tmp" "$2"
