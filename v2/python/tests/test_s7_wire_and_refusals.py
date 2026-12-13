"""S7 sweep (2026-12-13): wire shape and local refusals, offline.

Covers F03 (local refusals are AnhurQueryError 400, nothing sent), F05 (search
temporal filters), F07 (path escaping), F08 (session history reads the whole
session by default), F22 (manifest_global omits its unset limit) and F14
(QueryExecutor on ``{"records": null}``).

Junior Tip [why a recording fake and not mocks of internals]: each test asserts
what would have gone ON THE WIRE (method, path, params, body) or that NOTHING
went. That is the contract Go and TypeScript are held to; how the Python code
gets there is free to change.
"""

from typing import Any, Awaitable, Callable, Dict, List, Optional, Tuple

import pytest

from anhurdb import Memory, sessions_all
from anhurdb.client.exceptions import AnhurQueryError
from anhurdb.query import QueryExecutor


class RecordingConnection:
    """Records every request and answers with a fixed body."""

    def __init__(self, answer: Any) -> None:
        self.answer = answer
        self.calls: List[Tuple[str, str, Any]] = []

    async def get(self, path: str, params: Optional[Any] = None, raw_text: bool = False) -> Any:
        self.calls.append(("GET", path, params))
        return self.answer

    async def post(self, path: str, json_data: Any = None, params: Optional[Any] = None) -> Any:
        self.calls.append(("POST", path, json_data))
        return self.answer

    async def patch(self, path: str, json_data: Any = None, params: Optional[Any] = None) -> Any:
        self.calls.append(("PATCH", path, json_data))
        return self.answer


def _memory(answer: Any) -> Tuple[Memory, RecordingConnection]:
    """A Memory whose transport records instead of sending."""
    memory = Memory(api_key="k", url="https://example.invalid", user_id="u")
    recording = RecordingConnection(answer)
    memory._connection = recording  # type: ignore[assignment]
    return memory, recording


SEARCH_ANSWER: Dict[str, Any] = {"results": [], "count": 0, "retrieval": {"mode": "balanced"}}

# Every F03 site: (label, call, the INVALID_PARAM text the refusal must carry).
REFUSALS: List[Tuple[str, Callable[[Memory], Awaitable[Any]], str]] = [
    ("add without a session", lambda memory: memory.add("text"), "INVALID_PARAM: add: session_id is required"),
    ("add empty text", lambda memory: memory.add("", session_id="s"), "INVALID_PARAM: add: text cannot be empty"),
    ("add bad mode", lambda memory: memory.add("t", mode="x", session_id="s"), 'INVALID_PARAM: add: mode must be "ingest" or "regular"'),
    ("create empty session", lambda memory: memory.create("", "c"), "INVALID_PARAM: create: session_id is required"),
    ("create empty content", lambda memory: memory.create("s", ""), "INVALID_PARAM: create: content cannot be empty"),
    ("create_in_session", lambda memory: memory.create_in_session("t", ""), "INVALID_PARAM: create_in_session: session_uuid is required"),
    ("update score", lambda memory: memory.update(1, score=3), "INVALID_PARAM: update: update() cannot change score"),
    ("set_score range", lambda memory: memory.set_score(1, 11), "INVALID_PARAM: set_score: score must be between 1 and 10"),
    ("get_grounding depth", lambda memory: memory.get_grounding(1, max_depth=9), "INVALID_PARAM: get_grounding: max_depth"),
    ("profile empty tag", lambda memory: memory.profile(""), "INVALID_PARAM: profile: container_tag cannot be empty"),
    ("upload chat no session", lambda memory: memory.upload_file("a.txt", b"x", mode="chat"), "INVALID_PARAM: upload: session_id is required"),
    ("upload chat no anchor", lambda memory: memory.upload_file("a.txt", b"x", mode="chat", session_id="s"), "INVALID_PARAM: upload: linked_episodic_id"),
    ("link_consolidated", lambda memory: memory.link_consolidated([1], 0), "INVALID_PARAM: link_consolidated: consolidate_id must be > 0"),
    ("append_main_ids", lambda memory: memory.append_main_ids(0, [1]), "INVALID_PARAM: append_main_ids: record_id must be > 0"),
    ("append_related_ids", lambda memory: memory.append_related_ids(0, [1]), "INVALID_PARAM: append_related_ids: record_id must be > 0"),
    ("search empty query", lambda memory: memory.search("", sessions_all()), "INVALID_PARAM: search: query cannot be empty"),
    ("search bad mode", lambda memory: memory.search("q", sessions_all(), mode="x"), "INVALID_PARAM: 'mode'"),
    ("search negative budget", lambda memory: memory.search("q", sessions_all(), semantic_timeout_ms=-1), "INVALID_PARAM: 'semantic_timeout_ms'"),
    ("search specializations scope", lambda memory: memory.search("q", sessions_all(), specializations=["a"]), "INVALID_PARAM: 'specializations'"),
    ("search acervo_as_of scope", lambda memory: memory.search("q", sessions_all(), acervo_as_of="2026-01-01"), "INVALID_PARAM: 'acervo_as_of'"),
    ("search as_of with since", lambda memory: memory.search("q", sessions_all(), as_of="2026-01-01T00:00:00Z", since="2025-01-01T00:00:00Z"), "INVALID_PARAM: search: as_of is mutually exclusive with since/until"),
    ("acervo page", lambda memory: memory.get_acervo_page("", 1), "INVALID_PARAM: 'doc_key'"),
    ("list_chat empty", lambda memory: memory.list_chat(""), "INVALID_PARAM: list_chat: session_uuid is required"),
    ("history empty", lambda memory: memory.get_session_history(""), "INVALID_PARAM: get_session_history: session_uuid is required"),
    ("clusters empty", lambda memory: memory.get_session_clusters(""), "INVALID_PARAM: get_session_clusters: session_uuid is required"),
    ("manifest_session empty", lambda memory: memory.manifest_session(""), "INVALID_PARAM: manifest_session: session_uuid is required"),
]


@pytest.mark.parametrize("label,call,expected_text", REFUSALS, ids=[row[0] for row in REFUSALS])
async def test_local_refusal_is_the_400_query_error_and_sends_nothing(
    label: str, call: Callable[[Memory], Awaitable[Any]], expected_text: str
) -> None:
    memory, recording = _memory(SEARCH_ANSWER)
    with pytest.raises(AnhurQueryError) as refused:
        await call(memory)
    assert expected_text in str(refused.value), label
    assert refused.value.status_code == 400, label
    assert refused.value.kind == "invalid_request", label
    assert refused.value.retryable is False, label
    assert recording.calls == [], label


async def test_unconnected_memory_is_a_usage_error_not_a_retryable_transport_failure() -> None:
    async with Memory(api_key="k", url="http://127.0.0.1:9") as memory:
        pass  # closed on exit: the next call has no session
    with pytest.raises(AnhurQueryError) as refused:
        await memory.health()
    assert refused.value.status_code == 400 and refused.value.retryable is False
    assert "connection not established" in str(refused.value)


async def test_search_sends_the_temporal_window() -> None:
    memory, recording = _memory(SEARCH_ANSWER)
    await memory.search("q", sessions_all(), since="2025-01-01T00:00:00Z", until="2026-01-01T00:00:00Z")
    await memory.search_with_retrieval("q", sessions_all(), as_of="2026-01-01T00:00:00Z")
    await memory.search_session("q", session_uuid="s1", as_of="2026-02-01T00:00:00Z")
    first_body, second_body, third_body = (call[2] for call in recording.calls)
    assert (first_body["since"], first_body["until"]) == ("2025-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
    assert "as_of" not in first_body
    assert second_body["as_of"] == "2026-01-01T00:00:00Z" and "since" not in second_body
    assert third_body["as_of"] == "2026-02-01T00:00:00Z" and third_body["sessions"] == ["s1"]


async def test_search_without_a_window_sends_no_temporal_keys() -> None:
    memory, recording = _memory(SEARCH_ANSWER)
    await memory.search("q", sessions_all())
    assert not {"as_of", "since", "until"} & set(recording.calls[0][2])


async def test_session_uuid_is_one_escaped_path_segment() -> None:
    memory, recording = _memory({"records": [], "count": 0})
    hostile_uuid = "a/b?c=d#e"
    await memory.get_session_history(hostile_uuid)
    await memory.get_session_clusters(hostile_uuid)
    await memory.list_chat(hostile_uuid)
    await memory.manifest_session(hostile_uuid)
    paths = [call[1] for call in recording.calls]
    assert paths == [
        "/api/v1/sessions/a%2Fb%3Fc%3Dd%23e/history",
        "/api/v1/sessions/a%2Fb%3Fc%3Dd%23e/clusters",
        "/api/v1/chats/a%2Fb%3Fc%3Dd%23e",
        "/api/v1/chats/a%2Fb%3Fc%3Dd%23e/manifest",
    ]


async def test_session_history_reads_the_whole_session_by_default() -> None:
    memory, recording = _memory({"records": [], "count": 0})
    await memory.get_session_history("s1")
    await memory.get_session_history("s1", limit=10, offset=20)
    assert recording.calls[0][2] is None, "no limit/offset on the wire = the whole session"
    assert recording.calls[1][2] == {"limit": "10", "offset": "20"}


async def test_manifest_global_leaves_the_limit_to_the_server() -> None:
    memory, recording = _memory({"records": [], "count": 0, "has_more": False})
    await memory.manifest_global()
    await memory.manifest_global(limit=5, offset=10)
    assert recording.calls[0][2] is None, "Go/TS send nothing when unset; the server default is 100"
    assert recording.calls[1][2] == {"limit": "5", "offset": "10"}


async def test_query_executor_treats_null_records_as_empty() -> None:
    executor = QueryExecutor(RecordingConnection({"records": None, "count": 0}))
    assert await executor.execute_query({"filters": []}) == []


def test_local_refusal_is_still_a_value_error_for_old_callers() -> None:
    """Junior Tip [compat, 2026-12-13]: refusals were ValueError up to 4.2.0; the
    contract's 400 query error must still be caught by ``except ValueError``."""
    from anhurdb import AnhurInvalidArgumentError, AnhurQueryError
    from anhurdb.client.local_refusals import invalid_argument

    refusal = invalid_argument("search", "query cannot be empty")
    assert isinstance(refusal, AnhurInvalidArgumentError)
    assert isinstance(refusal, AnhurQueryError)
    assert isinstance(refusal, ValueError)
    assert refusal.status_code == 400
    assert refusal.kind == "invalid_request"
    assert refusal.retryable is False
    assert str(refusal) == "INVALID_PARAM: search: query cannot be empty"
