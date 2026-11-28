import json
import os
import urllib.error
import urllib.parse
import urllib.request


class RejectRedirects(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def reject_duplicate_keys(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate event field")
        result[key] = value
    return result


def event_object(event):
    if isinstance(event, (bytes, str)):
        if len(event) > 128 * 1024:
            raise ValueError("inventory event exceeds the size limit")
        try:
            event = json.loads(event, object_pairs_hook=reject_duplicate_keys)
        except (ValueError, RecursionError):
            raise ValueError("invalid inventory event JSON") from None
    if not isinstance(event, dict):
        raise ValueError("expected one inventory event object")
    return event


def relay_request(event, environment):
    try:
        target = environment["CLOUD_MANAGER_INVENTORY_EVENT_URL"]
        token = environment["CLOUD_MANAGER_API_TOKEN"]
        remote_identity = environment["CLOUD_MANAGER_INVENTORY_EVENT_REMOTE_IDENTITY"]
        region = environment["CLOUD_MANAGER_INVENTORY_EVENT_REGION"]
        url = urllib.parse.urlsplit(target)
    except (KeyError, ValueError):
        raise ValueError("invalid inventory event relay configuration") from None

    if (
        url.scheme != "https"
        or not url.hostname
        or url.username is not None
        or url.password is not None
        or url.query
        or url.fragment
        or not url.path.endswith("/inventory-events/native")
        or any(ch.isspace() or ord(ch) < 32 for ch in target)
        or not 32 <= len(token) <= 512
        or any(ord(ch) < 33 or ord(ch) > 126 for ch in token)
        or not remote_identity
        or not region
    ):
        raise ValueError("invalid inventory event relay configuration")

    notice = {
        "remote_identity": remote_identity,
        "region": region,
        "event": event_object(event),
    }
    try:
        body = json.dumps(notice, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8")
    except (UnicodeError, TypeError, ValueError, RecursionError):
        raise ValueError("invalid inventory event JSON") from None
    if len(body) > 128 * 1024:
        raise ValueError("inventory event exceeds the size limit")

    return urllib.request.Request(
        target,
        data=body,
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
        method="POST",
    )


def handler(event, _context):
    request = relay_request(event, os.environ)
    opener = urllib.request.build_opener(RejectRedirects())
    try:
        with opener.open(request, timeout=6) as response:
            status = response.status
    except urllib.error.HTTPError as error:
        error.close()
        raise RuntimeError("inventory event delivery failed (HTTP %s)" % error.code) from None
    except (OSError, ValueError):
        raise RuntimeError("inventory event delivery unavailable") from None
    if status != 202:
        raise RuntimeError("inventory event delivery failed (HTTP %s)" % status)
    return {"accepted": True}
