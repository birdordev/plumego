import json
import os
import unittest
import urllib.error
from unittest.mock import MagicMock, patch

from inventory_event import RejectRedirects, handler, relay_request


class RelayTest(unittest.TestCase):
    environment = {
        "CLOUD_MANAGER_INVENTORY_EVENT_URL": "https://cloud.example/v1/tenants/lab/projects/ops/cloud-accounts/tc/inventory-events/native",
        "CLOUD_MANAGER_API_TOKEN": "fixture-service-token-for-local-relay-01",
        "CLOUD_MANAGER_INVENTORY_EVENT_REMOTE_IDENTITY": "1234",
        "CLOUD_MANAGER_INVENTORY_EVENT_REGION": "ap-guangzhou",
    }

    def test_relay_matches_trusted_configuration(self):
        event = b'{"id":"first","region":"inbound-value","remote_identity":"inbound-owner"}'
        request = relay_request(event, self.environment)
        self.assertEqual(
            json.loads(request.data),
            {"remote_identity": "1234", "region": "ap-guangzhou", "event": json.loads(event)},
        )
        self.assertEqual(request.get_method(), "POST")
        self.assertEqual(request.get_header("Authorization"), "Bearer " + self.environment["CLOUD_MANAGER_API_TOKEN"])

    def test_invalid_input_or_configuration(self):
        for event in (b'{"id":1,"id":2}', b'[]', b'null', b'{} {}', {"payload": "x" * (128 * 1024)}):
            with self.subTest(event_type=type(event)), self.assertRaises(ValueError):
                relay_request(event, self.environment)
        for address in ("http://cloud.example/inventory-events/native", "https://user:password@cloud.example/inventory-events/native",
                        "https://cloud.example/inventory-events/native?extra=1", "https://cloud.example/inventory-events"):
            settings = {**self.environment, "CLOUD_MANAGER_INVENTORY_EVENT_URL": address}
            with self.subTest(address=address), self.assertRaises(ValueError):
                relay_request({}, settings)

    def test_handler_requires_persisted_receipt_and_sanitizes_failure(self):
        transport = MagicMock()
        with patch.dict(os.environ, self.environment, clear=True), patch("urllib.request.build_opener", return_value=transport) as opener:
            transport.open.return_value.__enter__.return_value.status = 202
            self.assertEqual(handler({"id": "event"}, None), {"accepted": True})
            self.assertEqual(transport.open.call_args.kwargs["timeout"], 6)
            policy = opener.call_args.args[0]
            self.assertIsInstance(policy, RejectRedirects)
            self.assertIsNone(policy.redirect_request(None, None, 302, "", None, "https://other.example/"))
            transport.open.return_value.__enter__.return_value.status = 200
            with self.assertRaisesRegex(RuntimeError, "HTTP 200"):
                handler({"id": "event"}, None)
            transport.open.side_effect = urllib.error.URLError("private upstream endpoint")
            with self.assertRaisesRegex(RuntimeError, "^inventory event delivery unavailable$"):
                handler({"id": "event"}, None)
