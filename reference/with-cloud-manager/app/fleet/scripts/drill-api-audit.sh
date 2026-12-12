set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
log=/var/lib/rancher/k3s/server/logs/audit.log
test -f "$log" && test ! -L "$log"
recent=$(tail -c 1048576 "$log")
printf '%s\n' "$recent" | grep -F "\"auditID\":\"$2\"" || test "$?" = 1
