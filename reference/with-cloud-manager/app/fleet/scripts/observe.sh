set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
printf 'service %s\n' "$(systemctl is-active cloud-manager-k3s 2>/dev/null || true)"
df -P -k /var/lib/rancher/k3s | awk 'NR==2 {printf "disk %s %s\n",$2,$4}'
df -P -i /var/lib/rancher/k3s | awk 'NR==2 {printf "inode %s %s\n",$2,$4}'
awk '/^MemTotal:/ {print "mem_total", $2} /^MemAvailable:/ {print "mem_available", $2}' /proc/meminfo
awk '/^cpu / {for (i=2;i<=9;i++) total+=$i; print "cpu", total, $5+$6}' /proc/stat
device=$(findmnt -n -o MAJ:MIN --target /var/lib/rancher/k3s || true)
awk -v dev="$device" '$1 ":" $2 == dev {print "io",$6,$10,$13; exit}' /proc/diskstats
awk 'NR>2 {sub(/:/, " "); if ($1 != "lo") {rx+=$2; rxd+=$5; tx+=$10; txd+=$13; n++}} END {if (n) printf "net %.0f %.0f %.0f %.0f\n",rx,tx,rxd,txd}' /proc/net/dev
journalctl -q --no-pager -u cloud-manager-k3s --since="5 minutes ago" -p warning -n 200 -o cat |
awk 'BEGIN {IGNORECASE=1} {m=tolower($0); if (m ~ /x509|certificate/) tls++; if (m ~ /no space|read-only file system/) disk++; if (m ~ /etcd|quorum/) etcd++; if (m ~ /timeout|deadline exceeded/) timeout++} END {print "diagnostic",tls+0,disk+0,etcd+0,timeout+0}'
if [ "$2" = "server" ]; then
    if command -v curl >/dev/null 2>&1; then
        curl --silent --fail --max-time 2 http://127.0.0.1:2381/metrics 2>/dev/null |
        awk '/^etcd_disk_wal_fsync_duration_seconds_sum[ {]/ {sum+=$NF} /^etcd_disk_wal_fsync_duration_seconds_count[ {]/ {count+=$NF} END {if (count > 0 && sum >= 0) printf "etcd_fsync %.0f\n", sum * 1000000 / count}'
    fi
    for cert in /var/lib/rancher/k3s/server/tls/server-ca.crt /var/lib/rancher/k3s/server/tls/client-admin.crt /var/lib/rancher/k3s/server/tls/etcd/server-client.crt; do
        if [ -f "$cert" ]; then
            expires=$(openssl x509 -in "$cert" -enddate -noout | cut -d= -f2-)
            printf 'cert %s\n' "$(date -u -d "$expires" +%s)"
        fi
    done
fi
