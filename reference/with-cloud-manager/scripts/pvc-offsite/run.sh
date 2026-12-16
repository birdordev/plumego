#!/usr/bin/env bash
set -euo pipefail
umask 077

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
module=$(cd "$script_dir/../.." && pwd -P)
k3s_image=rancher/k3s:v1.34.11-k3s1
pod_image=alpine:3.20
pause_image=rancher/mirrored-pause:3.10.2
postgres_image=postgres:17-alpine
rclone_image=rclone/rclone@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134

stage=$(mktemp -d "${TMPDIR:-/tmp}/plumego-pvc-offsite.XXXXXXXX")
prefix=$(basename "$stage" | tr '[:upper:]' '[:lower:]' | tr . -)
network=$prefix
source_node=$prefix-source
target_node=$prefix-target
remote_node=$prefix-webdav
database=$prefix-postgres
cleanup() {
  local status=$?
  local node
  trap - EXIT
  for node in "$source_node" "$target_node" "$database" "$remote_node"; do
    if docker container inspect "$node" >/dev/null 2>&1; then
      if [ "$status" -ne 0 ] && [ "$node" != "$remote_node" ]; then
        docker logs --tail 12 "$node" >&2 || printf 'Could not read logs for %s\n' "$node" >&2
      fi
      docker rm -fv "$node" >/dev/null || status=1
    fi
  done
  if docker network inspect "$network" >/dev/null 2>&1; then
    docker network rm "$network" >/dev/null || status=1
  fi
  rm -rf -- "$stage" || status=1
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

case "$(docker info -f '{{.OSType}}/{{.Architecture}}')" in
  linux/aarch64|linux/arm64) arch=arm64 ;;
  linux/x86_64|linux/amd64) arch=amd64 ;;
  *) printf 'A Linux Docker host with an arm64 or amd64 CPU is required.\n' >&2; exit 1 ;;
esac
for image in "$k3s_image" "$pod_image" "$pause_image" "$postgres_image" "$rclone_image"; do
  docker image inspect "$image" >/dev/null || docker pull "$image"
done

docker network create "$network" >/dev/null
webdav_password=$(python3 -c 'import secrets; print(secrets.token_hex(18))')
database_password=$(python3 -c 'import secrets; print(secrets.token_hex(18))')
docker run -d --network "$network" --name "$remote_node" --tmpfs /remote:rw,size=128m "$rclone_image" \
  serve webdav /remote --addr :8080 --user acceptance --pass "$webdav_password" >/dev/null
docker run -d --network "$network" --name "$database" --tmpfs /var/lib/postgresql/data:rw,size=512m \
  -e "POSTGRES_PASSWORD=$database_password" "$postgres_image" >/dev/null

container_ip() {
  docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$1"
}

start_cluster() {
  local node=$1
  docker run -d --network "$network" --name "$node" --privileged \
    --tmpfs /var/lib/rancher/k3s:rw,exec,size=1536m --tmpfs /var/lib/kubelet:rw,size=256m \
    --tmpfs /tmp:rw,exec,size=384m --tmpfs /var/log:rw,size=64m "$k3s_image" \
    server --disable traefik,servicelb,metrics-server,local-storage,coredns --disable-network-policy \
    --snapshotter native --kubelet-arg 'eviction-hard=imagefs.available<1Mi,nodefs.available<1Mi' >/dev/null
}

kube() {
  local node=$1
  shift
  docker exec "$node" kubectl "$@"
}

transfer() {
  local node=$1
  shift
  kube "$node" -n pvc-acceptance exec transfer -- "$@"
}

prepare_cluster() {
  local node=$1 root=$2 read_only=$3
  local deadline=$((SECONDS + 75))
  until kube "$node" get --raw /readyz >/dev/null 2>&1; do
    if [ "$SECONDS" -ge "$deadline" ] || [ "$(docker inspect -f '{{.State.Running}}' "$node")" != true ]; then
      kube "$node" get --raw /readyz
      return 1
    fi
    sleep 1
  done
  docker save "$pause_image" "$pod_image" | docker exec -i "$node" ctr images import - >/dev/null
  docker exec "$node" sh -ec 'mkdir -m 700 /tmp/pvc-acceptance; mkdir -m 700 /tmp/pvc-acceptance/data /tmp/pvc-acceptance/repository /tmp/pvc-acceptance/fixture'
  sed "s/READ_ONLY/$read_only/" "$script_dir/transfer-pod.yaml" | docker exec -i "$node" kubectl apply -f - >/dev/null
  kube "$node" -n pvc-acceptance wait --for=condition=Ready pod/transfer --timeout=75s
  mkdir -p "$root/fixture"
  kube "$node" get namespace pvc-acceptance -o json > "$root/namespace.json"
  kube "$node" -n pvc-acceptance get pvc data -o json > "$root/claim.json"
  kube "$node" get nodes -o json > "$root/nodes.json"
  docker exec "$node" cat /var/lib/rancher/k3s/server/tls/server-ca.crt > "$root/ca.pem"
  kube "$node" -n pvc-acceptance create token transfer --duration=30m > "$root/fixture/token"
}

install_fixture() {
  COPYFILE_DISABLE=1 tar -C "$2" -cf - . | docker exec -i "$1" tar -C /tmp/pvc-acceptance/fixture -xf -
}

start_cluster "$source_node"
start_cluster "$target_node"

GOOS=linux GOARCH=$arch CGO_ENABLED=0 go -C "$module" build -o "$stage/site-delivery" ./cmd/site-delivery
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go -C "$module" test -c -o "$stage/console.test" ./app/integration/api
docker cp "$remote_node:/usr/local/bin/rclone" "$stage/rclone"
obscured_webdav=$(docker exec "$remote_node" rclone obscure "$webdav_password")
encryption_password=$(python3 -c 'import secrets; print(secrets.token_hex(24))')
obscured_crypt=$(docker exec "$remote_node" rclone obscure "$encryption_password")
cat > "$stage/rclone.conf" <<EOF
[base]
type = webdav
url = http://$(container_ip "$remote_node"):8080/
vendor = other
user = acceptance
pass = $obscured_webdav
[encrypted]
type = crypt
remote = base:
password = $obscured_crypt
EOF

prepare_cluster "$source_node" "$stage/source" true
prepare_cluster "$target_node" "$stage/target" false
for site in source target; do
  cp "$stage/site-delivery" "$stage/rclone" "$stage/rclone.conf" "$stage/$site/fixture/"
done
cp "$stage/console.test" "$stage/target/fixture/"
printf 'application data before source failure\n' > "$stage/proof.txt"
docker exec -i "$source_node" sh -ec 'cat > /tmp/pvc-acceptance/data/proof.txt' < "$stage/proof.txt"
python3 "$script_dir/fixture.py" backup "$stage"
install_fixture "$source_node" "$stage/source/fixture"
transfer "$source_node" /fixture/site-delivery protection-tick -schedule /fixture/schedule.json > "$stage/backup.json"
transfer "$source_node" /fixture/site-delivery protection-tick -schedule /fixture/schedule.json > "$stage/replay.json"

docker stop -t 5 "$source_node" >/dev/null
test "$(docker inspect -f '{{.State.Running}}' "$source_node")" = false
printf 'Source cluster stopped; fetching into the independent target repository.\n'
python3 "$script_dir/fixture.py" recovery "$stage"
install_fixture "$target_node" "$stage/target/fixture"
for response in fetched fetched-again; do
  transfer "$target_node" /fixture/site-delivery pvc-files-fetch -pvc-files /fixture/pvc.json \
    -snapshot-transfer /fixture/transfer.json > "$stage/$response.json"
done
transfer "$target_node" /bin/sh -ec 'test -z "$(ls -A /data)"'
docker exec "$database" pg_isready >/dev/null
transfer "$target_node" /bin/busybox env \
  "CLOUD_MANAGER_TEST_DATABASE_URL=postgres://postgres:$database_password@$(container_ip "$database"):5432/postgres?sslmode=disable" \
  PLUMEGO_PVC_CONSOLE_PROFILE=/fixture/pvc.json /fixture/console.test \
  -test.run '^TestLivePVCRecoveryConsoleWorkflow$' -test.timeout=105s -test.v
transfer "$target_node" cat /data/recovered/recovery-report.json > "$stage/recovery-report.json"
transfer "$target_node" cat /data/recovered/data/proof.txt > "$stage/restored.txt"
test "$(docker inspect -f '{{.State.Running}}' "$source_node")" = false
python3 "$script_dir/fixture.py" verify "$stage"
