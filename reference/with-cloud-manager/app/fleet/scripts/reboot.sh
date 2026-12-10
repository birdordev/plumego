set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
store=/usr/local/lib/cloud-manager-k3s
test "$(cat "$store/owner")" = "$2"
umask 077
exec 9>"$store/lock"
flock -w 20 9
test "$(cat /proc/sys/kernel/random/boot_id)" = "$3"
journal="$store/reboot-$3"
if [ -e "$journal" ]; then
    test "$(cat "$journal")" = "$4"
    exit 0
fi
(set -C; printf '%s\n' "$4" >"$journal")
sync "$journal"
systemctl reboot --no-block
