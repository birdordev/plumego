import json
import sys
from collections import defaultdict, deque


REQUIRED_TESTS = {
    ("with-cloud-manager/internal/identity", "TestAcceptancePostgresAuthorization"),
    ("with-cloud-manager/internal/inventory", "TestAcceptancePostgresInventory"),
    ("with-cloud-manager/internal/operations", "TestAcceptanceLatencyCohortIndexUnderHistoryGrowth"),
    ("with-cloud-manager/internal/operations", "TestAcceptanceOperationWorkerPools"),
} | {
    ("with-cloud-manager/app/integration/cloud", f"TestAcceptancePriorityCloudCapacityReleaseEvidence/{provider}")
    for provider in ("tencent-cvm", "alibaba-ecs", "huawei-ecs")
}


def check_report(events):
    passed = set()
    failed = False
    output = defaultdict(lambda: deque(maxlen=40))
    for line in events:
        event = json.loads(line)
        action = event["Action"]
        package = event.get("Package", event.get("ImportPath", ""))
        test = event.get("Test", "")
        key = (package, test)

        if action in ("output", "build-output"):
            output[key].append(event["Output"])
        elif action == "pass":
            output.pop(key, None)
            if test:
                passed.add(key)
            else:
                print(f"PASS {package} ({event.get('Elapsed', 0):.2f}s)", flush=True)
        elif action == "skip":
            output.pop(key, None)
        elif action in ("fail", "build-fail"):
            failed = True
            print(f"FAIL {package} {test}".rstrip(), file=sys.stderr)
            print("".join(output.pop(key, ())), end="", file=sys.stderr)

    missing = REQUIRED_TESTS - passed
    for package, test in sorted(missing):
        print(f"Missing PostgreSQL PASS: {package} {test}", file=sys.stderr)
    if failed or missing:
        return False
    print(f"Confirmed {len(REQUIRED_TESTS)} required PostgreSQL test results")
    return True


if __name__ == "__main__":
    try:
        sys.exit(0 if check_report(sys.stdin) else 1)
    except (json.JSONDecodeError, KeyError, TypeError) as error:
        sys.exit(f"Invalid Go test event: {error}")
