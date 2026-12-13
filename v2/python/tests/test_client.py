"""
Unit tests for the AnhurDB Python SDK client layer.

Tests constructor validation, header setup, session management,
and the Memory client — all without a running server.
"""

import unittest
import os
import sys

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))

from anhurdb.client.connection import HTTPConnection
from anhurdb.client import DEFAULT_CLOUD_URL, Memory
from anhurdb.client.exceptions import AnhurError, AnhurAuthError, AnhurQueryError


class TestHTTPConnection(unittest.TestCase):
    """Tests for the HTTP connection layer."""

    def test_init_strips_trailing_slash(self):
        conn = HTTPConnection("http://localhost:8080/", "test_key")
        self.assertEqual(conn.base_url, "http://localhost:8080")

    def test_init_sets_x_api_key_header(self):
        """Must use X-API-Key (not Bearer) to match the server middleware."""
        conn = HTTPConnection("http://localhost:8080", "test_key")
        self.assertEqual(conn.headers["X-API-Key"], "test_key")
        self.assertNotIn("Authorization", conn.headers)

    def test_init_sets_user_agent(self):
        conn = HTTPConnection("http://localhost:8080", "test_key")
        self.assertIn("AnhurSDK-Python", conn.headers["User-Agent"])

    def test_init_sets_tenant_id(self):
        conn = HTTPConnection("http://localhost:8080", "key", tenant_id="t1")
        self.assertEqual(conn.headers["X-Tenant-ID"], "t1")

    def test_init_no_tenant_id(self):
        conn = HTTPConnection("http://localhost:8080", "key")
        self.assertNotIn("X-Tenant-ID", conn.headers)

    def test_mcp_tunnel_mode_is_gone(self):
        """4.0.0: REST is the only transport (the Python-only mode="mcp" was removed)."""
        with self.assertRaises(TypeError):
            HTTPConnection("http://localhost:8080", "key", mode="mcp")  # type: ignore[call-arg]
        self.assertFalse(hasattr(HTTPConnection("http://localhost:8080", "key"), "mode"))

    def test_rejects_crlf_in_tenant_id(self):
        """Header injection protection: CRLF in tenant_id must raise (typed)."""
        with self.assertRaises(AnhurQueryError):
            HTTPConnection("http://localhost:8080", "key", tenant_id="bad\r\nInjected: true")

    def test_rejects_crlf_in_api_key(self):
        """Header injection protection: CRLF in api_key must raise."""
        # Amended 2026-12-13 (S7 F03): was ValueError (the bug); a constructor
        # refusal is the contract's AnhurQueryError(status_code=400).
        with self.assertRaises(AnhurQueryError) as caught:
            HTTPConnection("http://localhost:8080", "bad\nkey")
        self.assertEqual(caught.exception.status_code, 400)

    def test_rejects_null_byte_in_tenant_id(self):
        with self.assertRaises(AnhurQueryError):
            HTTPConnection("http://localhost:8080", "key", tenant_id="bad\x00id")


class TestMemory(unittest.TestCase):
    """Tests for the Memory (simple API) class."""

    def test_requires_api_key(self):
        # Amended 2026-12-13 (S7 F03): was ValueError (the bug); a constructor
        # refusal is the contract's AnhurQueryError(status_code=400).
        with self.assertRaises(AnhurQueryError) as caught:
            Memory(api_key="")
        self.assertEqual(caught.exception.status_code, 400)
        self.assertFalse(caught.exception.retryable)

    def test_env_fallback(self):
        """Falls back to ANHUR_API_KEY env var."""
        os.environ["ANHUR_API_KEY"] = "env-key-123"
        try:
            mem = Memory()
            self.assertIsNotNone(mem)
            self.assertIn("mem-", mem.container_tag)
        finally:
            del os.environ["ANHUR_API_KEY"]

    def test_container_tag_derived(self):
        """Container tag is derived from API key hash when no user_id."""
        mem = Memory(api_key="test-key-123")
        self.assertTrue(mem.container_tag.startswith("mem-"))
        self.assertEqual(len(mem.container_tag), 16)  # "mem-" + 12 hex

    def test_container_tag_deterministic(self):
        """Same key must always produce same container tag."""
        mem1 = Memory(api_key="deterministic-key")
        mem2 = Memory(api_key="deterministic-key")
        self.assertEqual(mem1.container_tag, mem2.container_tag)

    def test_container_tag_explicit_user_id(self):
        mem = Memory(api_key="key", user_id="custom-user")
        self.assertEqual(mem.container_tag, "custom-user")

    def test_session_id_starts_with_container_tag(self):
        mem = Memory(api_key="key", user_id="agent-x")
        self.assertTrue(mem.session_id.startswith("agent-x-"))

    def test_session_id_format(self):
        """Session UUID is container_tag-YYYYMMDD-HHMMSS-<6hex> (timestamp + random suffix)."""
        mem = Memory(api_key="key", user_id="u1")
        parts = mem.session_id.split("-", 1)
        self.assertEqual(parts[0], "u1")
        # Remainder is YYYYMMDD-HHMMSS-<6hex> — the 6-hex random suffix (2026-07-04 parity)
        # makes two sessions created in the same UTC second collision-safe.
        self.assertRegex(parts[1], r"^\d{8}-\d{6}-[0-9a-f]{6}$")

    def test_new_session_changes_uuid(self):
        mem = Memory(api_key="key", user_id="u1")
        old = mem.session_id
        import time
        time.sleep(1.1)  # timestamp granularity is 1 second
        new = mem.new_session()
        self.assertNotEqual(old, new)
        self.assertEqual(mem.session_id, new)

    def test_new_session_does_not_register(self):
        """new_session() only rotates local id — create_session() registers."""
        mem = Memory(api_key="key", user_id="u1")
        local_id = mem.new_session()
        self.assertEqual(mem.session_id, local_id)
        self.assertTrue(local_id.startswith("u1-"))

    def test_repr(self):
        mem = Memory(api_key="key", user_id="agent-x")
        r = repr(mem)
        self.assertIn("agent-x", r)
        self.assertIn("Memory(", r)


class TestMemoryConstruction(unittest.TestCase):
    """Constructor defaults of the one client (``AnhurClient`` removed in 4.0.0)."""

    def test_requires_api_key(self):
        # Amended 2026-12-13 (S7 F03): was ValueError (the bug); a constructor
        # refusal is the contract's AnhurQueryError(status_code=400).
        with self.assertRaises(AnhurQueryError) as caught:
            Memory(api_key="")
        self.assertEqual(caught.exception.status_code, 400)
        self.assertFalse(caught.exception.retryable)

    def test_default_url_is_the_cloud_endpoint(self):
        # The removed AnhurClient alias defaulted to http://localhost:8080;
        # the one remaining client never did.
        client = Memory(api_key="test-key")
        self.assertEqual(client._connection.base_url, DEFAULT_CLOUD_URL)

    def test_custom_url(self):
        client = Memory(url="http://custom:9000", api_key="key")
        self.assertEqual(client._connection.base_url, "http://custom:9000")


if __name__ == "__main__":
    unittest.main()
