set -eu
uuid=$(tr A-F a-f </sys/class/dmi/id/product_uuid)
test "$uuid" = "$1"
. /etc/os-release
test "$ID" = "$2"
test "$VERSION_ID" = "$3"
ip -4 -o address show scope global | awk -v address="$4" '{split($4, ip, "/"); if (ip[1] == address) found=1} END {exit !found}'
test "$(timedatectl show -p NTPSynchronized --value)" = yes
test "$(ps -p 1 -o comm=)" = systemd
test -d /sys/fs/cgroup
test -z "$(swapon --noheadings)"
test -w /usr/local
if [ -n "$5" ]; then
    root=$(findmnt -n -o SOURCE /)
    disk=$(readlink -e -- "$5")
    test -b "$disk"
    test "$(lsblk -dn -o TYPE -- "$disk")" = disk
    lsblk -s -n -p -o NAME -- "$root" | grep -Fxq -- "$disk"
    ip -o link | grep -Fiq -- "link/ether $6 "
fi
uname -m
