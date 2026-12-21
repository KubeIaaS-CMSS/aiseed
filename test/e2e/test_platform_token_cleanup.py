"""Offline checks of the platform-token E2E fixture's failure cleanup.

Run: PYTHONPATH=test/e2e python3 -m unittest test_platform_token_cleanup -v
"""
from datetime import datetime, timedelta, timezone
from types import SimpleNamespace
import unittest
from unittest import mock

import platform_token_options as options


class TokenFixture:
    def __init__(self, *, secret="valid", cleanup_failure=None, retained=False,
                 reject_missing=False):
        self.rows = {}
        self.created = 0
        self.secret = secret
        self.cleanup_failure = cleanup_failure
        self.retained = retained
        self.reject_missing = reject_missing
        self.in_cleanup = False
        self.cleanup_ids = []
        self.readbacks = 0

    @staticmethod
    def response(status, body=None):
        return SimpleNamespace(status=status, json=lambda: body)

    def post(self, url, data):
        self.created += 1
        row = {"id": self.created, **data, "expires_at": None,
               "created_at": "2026-12-14T00:00:00Z"}
        self.rows[self.created] = row
        secret = (f"fixture-secret-{self.created}" if self.secret == "valid"
                  else self.secret)
        return self.response(201, {"item": row, "token": secret})

    def get(self, url):
        if self.in_cleanup:
            self.readbacks += 1
        now = datetime(2026, 12, 14, tzinfo=timezone.utc)
        return self.response(200, {"items": list(self.rows.values()),
            "total": len(self.rows),
            "scopes": ["read", "reversible_write", "all_write"],
            "expiry_policy": {"min_exclusive": now.isoformat(),
                "max_inclusive": (now + timedelta(days=3650)).isoformat()}})

    def delete(self, url):
        ident = int(url.rsplit("/", 1)[-1])
        if ident == 999999:
            self.in_cleanup = True
            return self.response(500 if self.reject_missing else 404)
        # An incomplete credential goes directly from creation to cleanup.
        if self.secret != "valid":
            self.in_cleanup = True
        if self.in_cleanup:
            self.cleanup_ids.append(ident)
            if ident == 1 and self.cleanup_failure:
                if isinstance(self.cleanup_failure, Exception):
                    raise self.cleanup_failure
                return self.response(self.cleanup_failure)
        if self.in_cleanup and self.retained and ident == 2:
            return self.response(204)
        return self.response(204 if self.rows.pop(ident, None) else 404)


class PlatformTokenCleanupTest(unittest.TestCase):
    def run_fixture(self, fixture, evidence):
        artifacts = mock.Mock()
        with mock.patch.object(options, "http", return_value=(200, {})):
            options.exercise_revoke_impact(SimpleNamespace(request=fixture),
                SimpleNamespace(base="http://fixture"), {}, "cleanup-test",
                evidence, artifacts)
        return artifacts

    def test_success_remembers_both_secrets_and_verifies_removal(self):
        fixture, evidence = TokenFixture(), []
        artifacts = self.run_fixture(fixture, evidence)
        self.assertEqual(artifacts.remember.call_args_list,
            [mock.call("fixture-secret-1"), mock.call("fixture-secret-2")])
        self.assertEqual(fixture.cleanup_ids, [1, 2])
        self.assertEqual(fixture.rows, {})
        self.assertGreater(fixture.readbacks, 0)
        self.assertEqual(evidence[-1]["remaining_owned"], [])

    def test_incomplete_credential_still_reclaims_known_id(self):
        for secret in (None, "", True):
            with self.subTest(secret=secret):
                fixture = TokenFixture(secret=secret)
                with self.assertRaisesRegex(AssertionError, "no plaintext"):
                    self.run_fixture(fixture, [])
                self.assertEqual(fixture.cleanup_ids, [1])
                self.assertEqual(fixture.rows, {})
                self.assertGreater(fixture.readbacks, 0)

    def test_cleanup_failure_does_not_abandon_other_credentials(self):
        for failure in (500, OSError("injected transport failure")):
            with self.subTest(failure=type(failure).__name__):
                fixture = TokenFixture(cleanup_failure=failure)
                with self.assertRaisesRegex(AssertionError, "cleanup"):
                    self.run_fixture(fixture, [])
                self.assertEqual(fixture.cleanup_ids, [1, 2])
                self.assertEqual(fixture.rows, {})
                self.assertGreater(fixture.readbacks, 0)

    def test_successful_delete_with_retained_row_is_failure(self):
        fixture = TokenFixture(retained=True)
        with self.assertRaisesRegex(AssertionError, "retained"):
            self.run_fixture(fixture, [])
        self.assertEqual(fixture.cleanup_ids, [1, 2])
        self.assertEqual(set(fixture.rows), {2})

    def test_business_failure_remains_failure_after_successful_cleanup(self):
        fixture = TokenFixture(reject_missing=True)
        with self.assertRaisesRegex(AssertionError, "missing token HTTP 500"):
            self.run_fixture(fixture, [])
        self.assertEqual(fixture.cleanup_ids, [1, 2])
        self.assertEqual(fixture.rows, {})


if __name__ == "__main__":
    unittest.main()
