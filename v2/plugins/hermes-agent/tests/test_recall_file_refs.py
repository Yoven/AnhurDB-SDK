"""Read side: staleness annotation in ``prefetch`` and the warning rendering.

Mirrors ``turn_recall_file_refs_test.go`` and ``turn_recall_render_file_refs_test.go``.
The block text is asserted LITERALLY: the warning must be byte-identical to the one the
Go plugin renders, and a block with no stale hit must be byte-identical to the block
produced before the feature existed.
"""

from __future__ import annotations

import json
from types import SimpleNamespace

import pytest

from file_refs_helpers import load, make_repository, sha256_of, write_test_file

SESSION_ID = "20261203_100000_cafe0002"
OTHER_SESSION_ID = "20261201_080000_beef0003"
WARNING_PREFIX = " ⚠ edited when this was written, differs on disk now: "
NOTE_LINE = (
    "A ⚠ note names files that were edited in the conversation a memory came from "
    "and that differ on disk now; that memory may describe older code."
)


def episodic_record(record_id, session_uuid, root, path, content):
    """A stored episodic record whose metadata carries one file ref."""
    return {
        "id": record_id, "uuid": session_uuid, "type": "episodic", "summary": "episode",
        "metadata": json.dumps({"file_refs": [{"root": str(root), "path": path, "sha256": sha256_of(content)}]}),
    }


def search_hit(record_id, record_type="fact", session_uuid=SESSION_ID, related_ids=(), metadata="", summary="the decision"):
    return {
        "record": {"id": record_id, "uuid": session_uuid, "type": record_type, "summary": summary,
                   "related_ids": list(related_ids), "metadata": metadata},
        "similarity": 0.91,
    }


def plain_block(summary="the decision"):
    return f"<anhur-recall>\nRelevant long-term memories for: q\n- [fact] {summary} (similarity 0.91)\n</anhur-recall>"


@pytest.fixture
def recall(make_provider, fake_anhurdb, tmp_path, monkeypatch, plugin):
    state, base_url = fake_anhurdb
    workspace = tmp_path.resolve() / "ws"
    (workspace / "home" / "user").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(workspace / "home" / "user"))
    repository = make_repository(workspace)
    edited_file = write_test_file(repository / "app.py", "print('v1')\n")
    provider = make_provider(url=base_url)
    provider._working_directory = lambda: str(repository)
    provider.initialize(session_id=SESSION_ID)
    return SimpleNamespace(
        provider=provider, state=state, repository=repository, file=edited_file,
        log=lambda: provider.config.log_path.read_text(encoding="utf-8"),
    )


def prefetch(recall):
    return recall.provider.prefetch("q")


def test_an_unchanged_file_leaves_the_block_byte_identical(recall):
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "print('v1')\n")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    assert prefetch(recall) == plain_block()
    assert "file-refs candidates=1 with_refs=1 flagged=0 unverifiable_refs=0 lookup=" in recall.log()


def test_an_edited_file_flags_the_satellite_via_the_parent_episodic_of_the_same_session(recall):
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "print('v0 old')\n")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    assert prefetch(recall) == (
        "<anhur-recall>\nRelevant long-term memories for: q\n" + NOTE_LINE + "\n"
        "- [fact] the decision (similarity 0.91)" + WARNING_PREFIX + "app.py\n</anhur-recall>"
    )
    assert "file-refs candidates=1 with_refs=1 flagged=1 unverifiable_refs=0" in recall.log()


def test_a_removed_file_is_flagged_as_removed(recall):
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "x")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    recall.file.unlink()
    assert "(similarity 0.91)" + WARNING_PREFIX + "app.py (removed)\n" in prefetch(recall)


def test_an_episodic_of_another_session_does_not_flag(recall):
    recall.state.stored_records = [episodic_record(11, OTHER_SESSION_ID, recall.repository, "app.py", "an older state")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    assert prefetch(recall) == plain_block()
    assert "with_refs=0 flagged=0" in recall.log()


def test_only_the_parent_of_the_same_session_counts_among_several_related(recall):
    recall.state.stored_records = [
        episodic_record(11, OTHER_SESSION_ID, recall.repository, "other.py", "x"),
        episodic_record(12, SESSION_ID, recall.repository, "app.py", "an older state"),
    ]
    recall.state.search_results = [search_hit(7, related_ids=[11, 12, 13])]
    block = prefetch(recall)
    assert WARNING_PREFIX + "app.py\n" in block and "other.py" not in block


def test_an_episodic_hit_reads_its_own_metadata_without_any_query(recall):
    own_metadata = episodic_record(11, SESSION_ID, recall.repository, "app.py", "an older state")["metadata"]
    recall.state.search_results = [search_hit(11, record_type="episodic", metadata=own_metadata, related_ids=[99])]
    block = prefetch(recall)
    assert "- [episodic] the decision (similarity 0.91)" + WARNING_PREFIX + "app.py\n" in block
    assert "POST /api/v1/query" not in recall.state.request_log
    assert recall.state.query_asts == []


def test_summary_types_are_never_checked_and_never_queried(recall):
    summary_metadata = episodic_record(11, SESSION_ID, recall.repository, "app.py", "old")["metadata"]
    recall.state.stored_records = [episodic_record(12, SESSION_ID, recall.repository, "app.py", "old")]
    recall.state.search_results = [
        search_hit(1, record_type="consolidated", metadata=summary_metadata, related_ids=[12]),
        search_hit(2, record_type="hub", related_ids=[12]),
        search_hit(3, record_type="router", related_ids=[12]),
    ]
    block = prefetch(recall)
    assert "⚠" not in block
    assert recall.state.query_asts == []


def test_one_batched_query_with_an_explicit_limit_and_the_episodic_filter(recall):
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "x")]
    recall.state.search_results = [
        search_hit(7, related_ids=[11, 12, 12]), search_hit(8, record_type="decision", related_ids=[12, 13, 0, -4]),
    ]
    prefetch(recall)
    assert len(recall.state.query_asts) == 1
    ast = recall.state.query_asts[0]
    assert ast["filters"] == {"id": {"$in": [11, 12, 13]}, "type": {"$eq": "episodic"}}
    assert ast["pagination"]["limit"] == 3  # explicit: the server's default page is 50


def test_parent_ids_are_capped_at_two_hundred(plugin):
    recall_module = load("recall_file_refs")
    hits = [{"type": "fact", "related_ids": list(range(1, 151))}, {"type": "risk", "related_ids": list(range(100, 400))}]
    parent_ids = recall_module.collect_satellite_parent_ids(hits)
    assert recall_module.MAX_FILE_REF_PARENT_IDS == 200
    assert parent_ids == list(range(1, 201))
    assert recall_module.FILE_REF_LOOKUP_BUDGET_SECONDS == 1.5


def test_a_query_failure_fails_open_with_one_log_line(recall):
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "an older state")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    recall.state.failing_paths.add("/api/v1/query")
    assert prefetch(recall) == plain_block()  # exactly the block without the feature
    assert "turn-recall: file-refs lookup failed open" in recall.log()
    assert "lookup=failed" in recall.log()


def test_a_lookup_slower_than_its_budget_fails_open(recall, monkeypatch):
    monkeypatch.setattr(load("recall_file_refs"), "FILE_REF_LOOKUP_BUDGET_SECONDS", 0.2)
    recall.state.query_delay_seconds = 1.0
    recall.state.stored_records = [episodic_record(11, SESSION_ID, recall.repository, "app.py", "an older state")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    assert prefetch(recall) == plain_block()
    assert "turn-recall: file-refs lookup failed open" in recall.log()


def test_the_lookup_never_gets_more_than_what_is_left_of_the_prefetch_timeout(plugin, monkeypatch):
    recall_module = load("recall_file_refs")
    seen_timeouts = []
    gateway = SimpleNamespace(fetch_episodics=lambda parent_ids, timeout_seconds: seen_timeouts.append(timeout_seconds) or [])
    clock = load("recall_file_refs").time
    now = clock.monotonic()
    log_lines = []
    recall_module.annotate_stale_hits(gateway, [{"type": "fact", "related_ids": [5], "session": "s"}], "/work", now + 0.4, log_lines.append)
    assert len(seen_timeouts) == 1 and seen_timeouts[0] <= 0.4  # less than the 1.5 s cap: the deadline wins
    seen_timeouts.clear()
    recall_module.annotate_stale_hits(gateway, [{"type": "fact", "related_ids": [5], "session": "s"}], "/work", now - 1, log_lines.append)
    assert seen_timeouts == []  # no time left: the lookup is not even attempted
    assert any("failed open" in line for line in log_lines)


def test_a_bug_inside_the_annotation_leaves_every_hit_untouched(plugin, monkeypatch):
    recall_module = load("recall_file_refs")
    hits = [{"type": "episodic", "metadata": "{}", "session": "s"}, {"type": "fact", "related_ids": [], "session": "s"}]
    def explode(refs, check_run):
        raise ValueError("bug")

    monkeypatch.setattr(recall_module, "evaluate_file_refs", explode)
    monkeypatch.setattr(recall_module, "refs_for_hit", lambda hit, parents: [object()])
    log_lines = []
    recall_module.annotate_stale_hits(SimpleNamespace(), hits, "/work", 10 ** 12, log_lines.append)
    assert all("stale_files" not in hit for hit in hits)
    assert log_lines == ["turn-recall: file-refs failed open: ValueError: bug"]


def test_a_root_outside_the_working_directory_is_unverifiable_not_stale(recall, tmp_path):
    foreign = make_repository(tmp_path.resolve() / "ws", name="foreign")
    write_test_file(foreign / "app.py", "now")
    recall.state.stored_records = [episodic_record(11, SESSION_ID, foreign, "app.py", "before")]
    recall.state.search_results = [search_hit(7, related_ids=[11])]
    assert prefetch(recall) == plain_block()
    assert "flagged=0 unverifiable_refs=1" in recall.log()


# -- rendering --------------------------------------------------------------


def stale(display_path, reason="changed"):
    return load("file_refs_evaluate").StaleFile(display_path=display_path, reason=reason)


def test_the_warning_text_is_byte_identical_to_the_go_renderer(plugin):
    warning_module = load("stale_warning")
    render = warning_module.render_stale_warning
    assert render([]) == ""
    assert render([stale("a/b.go")]) == " ⚠ edited when this was written, differs on disk now: a/b.go"
    assert render([stale("a/b.go"), stale("c.go", "removed")]) == (
        " ⚠ edited when this was written, differs on disk now: a/b.go, c.go (removed)"
    )
    five = [stale(f"f{number}.go") for number in range(5)]
    assert render(five) == " ⚠ edited when this was written, differs on disk now: f0.go, f1.go, f2.go (+2 more)"
    assert warning_module.MAX_STALE_FILES_SHOWN == 3
    assert warning_module.STALE_NOTE_SENTENCE == NOTE_LINE
    assert render([stale("</anhur-recall>x.md")]) == WARNING_PREFIX + "‹/anhur-recall›x.md"


def test_the_note_appears_only_when_a_rendered_line_is_stale(plugin):
    format_block = load("transcript").format_recall_block
    backlog = load("memory_queue").BacklogSummary()
    plain_hits = [{"type": "fact", "summary": "one", "similarity": 0.5}]
    assert format_block("q", plain_hits, backlog) == (
        "<anhur-recall>\nRelevant long-term memories for: q\n- [fact] one (similarity 0.50)\n</anhur-recall>"
    )
    stale_hit = {"type": "fact", "summary": "two", "similarity": 0.25, "stale_files": [stale("x.py")]}
    flagged = format_block("q", plain_hits + [stale_hit], backlog)
    assert flagged == (
        "<anhur-recall>\nRelevant long-term memories for: q\n" + NOTE_LINE + "\n- [fact] one (similarity 0.50)\n"
        "- [fact] two (similarity 0.25)" + WARNING_PREFIX + "x.py\n</anhur-recall>"
    )
    # a stale hit with no summary renders no line, so it must not make the note appear
    invisible_stale = {"type": "fact", "summary": "  ", "similarity": 0.1, "stale_files": [stale("x.py")]}
    assert "⚠" not in format_block("q", plain_hits + [invisible_stale], backlog)
