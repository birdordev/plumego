set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
store=/usr/local/lib/cloud-manager-k3s
exec 9>"$store/lock"
flock -w 30 9
test "$(cat "$store/owner")" = "$2"
test "$(sha256sum "$store/$4" | cut -d" " -f1)" = "$4"
current=$(readlink "$store/active")
case "$current" in
    "$store/$3") ;;
    "$store/$4") ;;
    *) exit 1 ;;
esac
prior=$(systemctl show cloud-manager-k3s -p MainPID --value)
if [ "$current" != "$store/$4" ]; then
    tmp=$(mktemp -d "$store/upgrade.XXXXXXXX")
    trap 'rmdir -- "$tmp" 2>/dev/null || true' EXIT
    ln -s "$store/$4" "$tmp/active"
    mv -fT "$tmp/active" "$store/active"
fi
if [ "$prior" = 0 ] || [ "$(readlink "/proc/$prior/exe" 2>/dev/null || true)" != "$store/$4" ]; then
    systemctl restart cloud-manager-k3s
fi
systemctl is-active --quiet cloud-manager-k3s
