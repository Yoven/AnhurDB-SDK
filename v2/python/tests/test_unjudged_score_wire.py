"""Wire-level proof of the "explicit score 0 means unjudged" rule.

Covers EVERY Python write path that sends a ``weight`` derived from ``score``:
``create()``, ``add(mode="regular")`` and ``add()`` with a pinned score.
Omitted-score behaviour (score 5, weight 0.5) is the pre-existing contract and
is re-asserted only as a guard next to the new cases.
"""

from __future__ import annotations

from typing import Any, Awaitable, Callable, Dict, List, Optional

import pytest

from anhurdb import Memory
from anhurdb.client.unjudged_weight import UNJUDGED_WEIGHT_SEED, weight_seed_for_score


class PostRecordingConnection:
    """Captures POST payloads instead of sending them."""

    def __init__(self) -> None:
        self.posted_payloads: List[Dict[str, Any]] = []

    async def post(self, path: str, payload: Any = None) -> Any:
        assert path == "/api/v1/records"
        self.posted_payloads.append(payload)
        return {"id": 1}


def build_memory() -> tuple[Memory, PostRecordingConnection]:
    memory = Memory(api_key="test-key-000000000000000000000000")
    recording_connection = PostRecordingConnection()
    memory._connection = recording_connection  # type: ignore[assignment]
    return memory, recording_connection


async def write_with_create(memory: Memory, score: Optional[int]) -> None:
    if score is None:
        await memory.create("sess-1", "text")
    else:
        await memory.create("sess-1", "text", score=score)


async def write_with_add_regular(memory: Memory, score: Optional[int]) -> None:
    await memory.add("text", mode="regular", session_id="sess-1", score=score)


async def write_with_add_pinned(memory: Memory, score: Optional[int]) -> None:
    # A pinned score forces the records door even in the default ingest mode.
    await memory.add("text", session_id="sess-1", score=score)


WRITE_PATHS: List[tuple[str, Callable[[Memory, Optional[int]], Awaitable[None]]]] = [
    ("create", write_with_create),
    ("add_regular", write_with_add_regular),
    ("add_pinned", write_with_add_pinned),
]

SCORE_CASES = [
    ("explicit_zero", 0, 0, 0.5),
    ("explicit_seven", 7, 7, 0.7),
    ("omitted", None, 5, 0.5),
]


@pytest.mark.asyncio
@pytest.mark.parametrize("path_name,write_path", WRITE_PATHS)
@pytest.mark.parametrize("case_name,score_argument,expected_score,expected_weight", SCORE_CASES)
async def test_score_and_weight_on_the_wire(
    path_name: str,
    write_path: Callable[[Memory, Optional[int]], Awaitable[None]],
    case_name: str,
    score_argument: Optional[int],
    expected_score: int,
    expected_weight: float,
) -> None:
    if path_name == "add_pinned" and score_argument is None:
        pytest.skip("an omitted score on the ingest door never reaches /records")
    memory, recording_connection = build_memory()
    await write_path(memory, score_argument)
    assert len(recording_connection.posted_payloads) == 1
    payload = recording_connection.posted_payloads[0]
    assert payload["score"] == expected_score
    assert payload["weight"] == expected_weight


def test_rule_function_boundaries() -> None:
    assert UNJUDGED_WEIGHT_SEED == 0.5
    assert weight_seed_for_score(0) == 0.5
    assert weight_seed_for_score(1) == 0.1
    assert weight_seed_for_score(10) == 1.0
    assert weight_seed_for_score(-3) == -0.3
