import hashlib
import json
import pathlib
import sys
from datetime import datetime, timezone


def load(path):
    return json.loads(path.read_bytes())


def write(path, document):
    path.write_text(json.dumps(document), encoding="utf-8")


def snapshot_timestamp(value):
    # The snapshot manifest uses UTC RFC3339Nano, while datetime stores microseconds.
    seconds, _, fraction = value.rstrip("Z").partition(".")
    return datetime.fromisoformat(f"{seconds}.{fraction[:6]:0<6}+00:00")


def profile(stage):
    claim = load(stage / "claim.json")
    cluster = load(stage / "namespace.json")["metadata"]["uid"]
    addresses = load(stage / "nodes.json")["items"][0]["status"]["addresses"]
    address = next(item["address"] for item in addresses if item["type"] == "InternalIP")
    binding = {
        "cluster_uid": cluster,
        "namespace": "pvc-acceptance",
        "claim": "data",
        "uid": claim["metadata"]["uid"],
    }
    return {
        "name": "acceptance-application",
        "mount": "/data",
        "repository": "/repository",
        "kubernetes": {
            "endpoint": f"https://{address}:6443",
            "allowed_endpoint_cidrs": [f"{address}/32"],
            "ca_pem": (stage / "ca.pem").read_text(encoding="utf-8"),
            "bearer_token_file": "/fixture/token",
            "identity_namespace": binding["namespace"],
            "identity_uid": cluster,
            "namespaces": [binding["namespace"]],
        },
    }, binding


def write_backup(root, config):
    capture, source = profile(root / "source")
    capture["source"] = source
    write(root / "quiesced.json", {"at": datetime.now(timezone.utc).isoformat()})
    write(root / "source/fixture/pvc.json", capture)
    write(root / "source/fixture/schedule.json", {
        "name": "acceptance-daily",
        "timezone": "UTC",
        "at": "00:00",
        "missed": "latest",
        "source": "pvc-files",
        "source_profile": "/fixture/pvc.json",
        "transfer_profile": "/fixture/transfer.json",
        "verify_remote_on_replay": True,
    })
    write(root / "source/fixture/transfer.json", config)


def write_recovery(root, config):
    backup = load(root / "backup.json")
    snapshot = backup["snapshot"]
    receipt = backup["remote"]
    if backup["state"] != "created" or backup["remote_verification"] != "payload" or receipt["id"] != snapshot["id"]:
        raise ValueError("scheduled backup did not publish a verified remote copy")
    replay = load(root / "replay.json")
    if replay["state"] != "reused" or replay["remote_verification"] != "payload" or replay["remote"] != receipt:
        raise ValueError("source retry did not reconcile the same remote receipt")
    _, source = profile(root / "source")
    restore, target = profile(root / "target")
    if source["cluster_uid"] == target["cluster_uid"] or source["uid"] == target["uid"]:
        raise ValueError("source and target must be distinct clusters and PVCs")
    captured = snapshot_timestamp(snapshot["created_at"])
    quiesced = datetime.fromisoformat(load(root / "quiesced.json")["at"])
    now = datetime.now(timezone.utc)
    if not quiesced <= captured <= now:
        raise ValueError("backup receipt is outside the recorded quiesce and outage window")
    restore.update(
        source=source, target=target, backup_id=snapshot["id"], manifest_sha256=receipt["manifest_sha256"],
        new_directory="recovered", console_recovery=True,
        recovery={
            "recovery_point_at": quiesced.isoformat(),
            "failure_at": now.isoformat(),
            "max_rpo_ms": 300000,
            "max_rto_ms": 600000,
            "sample": "proof.txt",
            "sample_sha256": hashlib.sha256((root / "proof.txt").read_bytes()).hexdigest(),
        },
    )
    config["backup_id"] = snapshot["id"]
    write(root / "target/fixture/pvc.json", restore)
    write(root / "target/fixture/transfer.json", config)


def verify_fetch(root):
    backup = load(root / "backup.json")
    first = load(root / "fetched.json")
    second = load(root / "fetched-again.json")
    if first != backup["remote"] or first != second:
        raise ValueError("published and fetched snapshots differ")
    report = load(root / "recovery-report.json")
    target = load(root / "target/fixture/pvc.json")["target"]
    if report["target_uid"] != target["uid"] or not report["objectives_met"]:
        raise ValueError("recovery receipt did not prove the destination identity and objectives")
    if (root / "proof.txt").read_bytes() != (root / "restored.txt").read_bytes():
        raise ValueError("restored PVC contents differ from the original sample")
    print(f'Recovered {first["id"]} from encrypted WebDAV; RPO {report["observed_rpo_ms"]} ms, RTO {report["observed_rto_ms"]} ms')


def main():
    operation, root = sys.argv[1:3]
    root = pathlib.Path(root)
    config = {"rclone": "/fixture/rclone", "config": "/fixture/rclone.conf", "remote": "encrypted",
              "backend": "webdav", "prefix": "pvc-offsite", "repository": "/repository"}
    if operation == "backup":
        write_backup(root, config)
    elif operation == "recovery":
        write_recovery(root, config)
    elif operation == "verify":
        verify_fetch(root)
    else:
        raise ValueError("unknown fixture operation")


if __name__ == "__main__":
    main()
