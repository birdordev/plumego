#!/bin/sh
set -eu

if [ "$#" -ne 3 ]; then
    printf '%s\n' 'usage: sh app/integration/cloud/testdata/kubernetes-site-node-alert-supervisor.sh DOCKER_CONTEXT FIXTURE_LABEL PRIVATE_FAULT_DIRECTORY' >&2
    exit 2
fi

docker_context=$1
fixture_label=$2
fault_directory=$3
case "$fixture_label" in
    ''|-*|*[!a-zA-Z0-9_.-]*) exit 2 ;;
esac
case "$fault_directory" in
    /*) ;;
    *) exit 2 ;;
esac

: "${CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE:?set the private Kubernetes fixture file}"
: "${CLOUD_MANAGER_TEST_DATABASE_URL:?set the isolated PostgreSQL test database}"
export CLOUD_MANAGER_TEST_KUBERNETES_NODE_FAULT_DIRECTORY="$fault_directory"

in_context() {
    docker --context "$docker_context" "$@"
}

fixture_container() {
    container=$1
    binding=$(in_context inspect -f '{{index .Config.Labels "plumego.acceptance"}} {{.State.Running}} {{.State.Paused}}' "$container")
    test "$binding" = "$fixture_label true false" || return 1
    in_context inspect -f '{{.Id}}' "$container"
}

control_plane=$(fixture_container "$fixture_label-server")
agent=$(fixture_container "$fixture_label-agent")
test "$agent" != "$control_plane"
mkdir -m 700 "$fault_directory"

interrupted=false
restored=false
test_pid=
restore_agent() {
    paused=$(in_context inspect -f '{{.State.Paused}}' "$agent") || return 1
    if [ "$paused" = true ]; then
        in_context unpause "$agent" > /dev/null || return 1
    fi
    restored=true
}
cleanup() {
    cleanup_status=0
    if "$interrupted" && ! "$restored"; then
        restore_agent || cleanup_status=1
    fi
    if [ -n "$test_pid" ] && kill -0 "$test_pid" 2>/dev/null; then
        kill "$test_pid"
        wait "$test_pid" || :
    fi
    return "$cleanup_status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

go test -race -count=1 -timeout 4m ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteNodeAlerts$' -v &
test_pid=$!
while kill -0 "$test_pid" 2>/dev/null; do
    if ! "$interrupted" && test -f "$fault_directory/interrupt-agent"; then
        interrupted=true
        in_context pause "$agent" > /dev/null
    fi
    if "$interrupted" && ! "$restored" && test -f "$fault_directory/restore-agent"; then
        restore_agent
    fi
    sleep 1
done
status=0
wait "$test_pid" || status=$?
test_pid=
exit "$status"
