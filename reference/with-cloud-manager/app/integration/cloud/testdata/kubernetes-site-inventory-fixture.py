"""为专用 Kubernetes 专项盘点验收生成只读凭据文件。"""

import argparse
import base64
import binascii
import ipaddress
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
from urllib.parse import urlsplit

NAMESPACE = "cmp-k3s-acceptance"
ANCHOR_NAMESPACE = f"{NAMESPACE}-anchor"
SITE = "dev-local"
CREDENTIAL_REVISION = 2

READERS = {
    "node_reader": "node-reader",
    "storage_reader": "storage-reader",
    "service_reader": "service-reader",
    "ingress_reader": "ingress-reader",
    "namespace_policy_reader": "namespace-policy-reader",
    "workload_policy_reader": "workload-policy-reader",
}


def query(kubeconfig, cache, *arguments):
    try:
        return subprocess.run(
            ["kubectl", "--kubeconfig", str(kubeconfig), "--cache-dir", cache, *arguments],
            capture_output=True,
            check=True,
            text=True,
            timeout=30,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        raise SystemExit(f"kubectl {arguments[0]} 执行失败，请核对专用集群及验收角色") from None


def prepare_cluster(kubectl):
    prefix = ("config", "view", "--minify", "--flatten", "--raw")
    server = kubectl(*prefix, "-o", "jsonpath={.clusters[0].cluster.server}")
    try:
        endpoint = urlsplit(server)
        loopback = ipaddress.ip_address(endpoint.hostname).is_loopback
    except ValueError:
        loopback = False
    if not loopback or endpoint.scheme != "https" or endpoint.username or endpoint.path not in ("", "/"):
        raise SystemExit("验收 kubeconfig 必须指向专用的回环 HTTPS 端点")
    raw_ca = kubectl(*prefix, "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}")
    ca = base64.b64decode(raw_ca, validate=True).decode("ascii")
    if "-----BEGIN CERTIFICATE-----" not in ca:
        raise SystemExit("专用集群的 kubeconfig 缺少 CA")
    version = json.loads(kubectl("get", "--raw", "/version"))["gitVersion"]
    uid = kubectl("get", "namespace", ANCHOR_NAMESPACE, "-o", "jsonpath={.metadata.uid}")
    if not uid:
        raise SystemExit("专用集群缺少验收锚点 UID")
    return server, ca, version, uid


def issue_reader(kubectl, name):
    uid = kubectl("--namespace", NAMESPACE, "get", "serviceaccount", name, "-o", "jsonpath={.metadata.uid}")
    token = kubectl("--namespace", NAMESPACE, "create", "token", name, "--duration=30m")
    if not uid or not token:
        raise SystemExit(f"验收身份 {name} 缺少 UID 或令牌")
    return {"namespace": NAMESPACE, "name": name, "uid": uid}, token


def write_reader(directory, name, credentials):
    account, token = credentials
    path = directory / f"{name}.token"
    path.write_text(f"{token}\n", encoding="ascii")
    return {"bearer_token_file": str(path), "service_account": account}


def write_fixture(directory, identity, issued, readers):
    server, ca, version, uid = identity
    profile = {
        "credential_ref": "fixture/live-k3s-inventory",
        "credential_revision": CREDENTIAL_REVISION,
        "site": SITE,
        "endpoint": server,
        "ca_pem": ca,
        "identity_namespace": ANCHOR_NAMESPACE,
        "identity_uid": uid,
        "namespaces": [NAMESPACE],
        **write_reader(directory, "inventory-reader", issued["inventory-reader"]),
    }
    for key, name in readers.items():
        private_reader = directory / f"{name}.json"
        private_reader.write_text(json.dumps({
            "cloud_identity": f"kubernetes-site:{uid}:{SITE}",
            "credential_revision": CREDENTIAL_REVISION,
            **write_reader(directory, name, issued[name]),
        }), encoding="ascii")
        profile[key] = str(private_reader)
    path = directory / "fixture.json"
    path.write_text(json.dumps({"profile": profile, "git_version": version}), encoding="ascii")
    return path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("kubeconfig", type=Path, help="专用回环集群的 kubeconfig")
    parser.add_argument("directory", type=Path, help="尚未创建的私有输出目录")
    specialty = parser.add_mutually_exclusive_group()
    specialty.add_argument("--only-storage-classes", action="store_true", help="仅签发基础盘点及存储类读取身份")
    specialty.add_argument("--only-volume-snapshots", action="store_true", help="仅签发基础盘点及卷快照读取身份")
    args = parser.parse_args()
    readers = READERS
    if args.only_storage_classes:
        readers = {"storage_class_reader": "storage-class-reader"}
    elif args.only_volume_snapshots:
        readers = {"volume_snapshot_reader": "volume-snapshot-reader"}

    kubeconfig = args.kubeconfig.resolve()
    directory = args.directory.resolve()
    parent = directory.parent
    if directory.exists() or not parent.is_dir():
        raise SystemExit("需要位于现有私有父目录内的全新输出目录")
    parent_info = parent.stat()
    if parent_info.st_uid != os.geteuid() or parent_info.st_mode & 0o077:
        raise SystemExit("夹具父目录必须由当前用户独占")
    with tempfile.TemporaryDirectory(prefix="kubectl-", dir=parent) as cache:
        def kubectl(*arguments):
            return query(kubeconfig, cache, *arguments)

        identity = prepare_cluster(kubectl)
        issued = {name: issue_reader(kubectl, name) for name in ("inventory-reader", *readers.values())}
    if len({token for _, token in issued.values()}) != len(issued):
        raise SystemExit("专项读取身份必须具有独立令牌")

    os.umask(0o077)
    directory.mkdir(mode=0o700)
    try:
        path = write_fixture(directory, identity, issued, readers)
    except BaseException:
        shutil.rmtree(directory)
        raise
    print(path)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, TypeError, KeyError, binascii.Error):
        raise SystemExit("无法读取集群元数据或写入私有验收夹具") from None
