"""Write side end to end: ``sync_turn`` against the fake AnhurDB server.

Mirrors ``file_refs_persist_test.go`` and ``document_upload_persist_test.go``: refs and
attachments are produced only for a turn delivered directly, in the order ingest ->
upload -> ONE patch per record, and nothing in that phase can change what was
delivered.
"""

from __future__ import annotations

from types import SimpleNamespace

import pytest

from file_refs_helpers import load, make_repository, sha256_of, tool_call, turn_messages, write_test_file

SESSION_ID = "20261203_090000_cafe0001"


@pytest.fixture
def session(make_provider, fake_anhurdb, tmp_path, monkeypatch, plugin):
    """A started provider whose working directory is a repository with a .md and a .py."""
    state, base_url = fake_anhurdb
    workspace = tmp_path.resolve() / "ws"
    (workspace / "home" / "user").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(workspace / "home" / "user"))
    repository = make_repository(workspace)
    notes_file = write_test_file(repository / "notes.md", "# notes\nwhat we decided\n")
    code_file = write_test_file(repository / "app.py", "print('v1')\n")
    # no real sleeps between retries: the failure paths below would cost ~1.5 s each
    monkeypatch.setattr(load("delivery_retry"), "DELIVERY_RETRY_BACKOFF_SECONDS", (0.0, 0.0, 0.0))
    monkeypatch.setattr(load("file_refs_sync"), "pause_between_attempts", lambda seconds: None)
    monkeypatch.setattr(load("document_upload"), "pause_between_attempts", lambda seconds: None)
    provider = make_provider(url=base_url)
    provider._working_directory = lambda: str(repository)
    provider.initialize(session_id=SESSION_ID)
    messages = turn_messages(
        tool_call("write_file", {"path": str(notes_file), "content": "..."}),
        tool_call("patch", {"path": str(code_file)}),
    )
    return SimpleNamespace(
        provider=provider, state=state, repository=repository, notes=notes_file, code=code_file,
        messages=messages, workspace=workspace,
        log=lambda: provider.config.log_path.read_text(encoding="utf-8"),
    )


def sync(session, messages=None):
    session.provider.sync_turn("what did we decide?", "we decided", session_id=SESSION_ID,
                               messages=session.messages if messages is None else messages)


def test_one_upload_for_the_document_and_one_patch_with_both_refs(session):
    sync(session)
    state = session.state
    assert len(state.ingested) == 1
    assert len(state.uploads) == 1
    upload = state.uploads[0]
    assert upload["filename"] == "notes.md"
    assert upload["content"] == session.notes.read_bytes()  # the bytes on disk, which hash to the stored sha
    assert upload["fields"] == {"mode": "chat", "session_id": SESSION_ID, "linked_episodic_id": "1"}
    assert len(state.patches) == 1
    refs = state.patches[0]["metadata"]["file_refs"]
    assert state.patches[0]["record_id"] == 1
    assert refs == [
        {"root": str(session.repository), "path": "notes.md", "sha256": sha256_of(session.notes.read_bytes()),
         "upload_record_id": 901},
        {"root": str(session.repository), "path": "app.py", "sha256": sha256_of(session.code.read_bytes())},
    ]
    assert "upload_record_id" not in refs[1]


def test_calls_happen_in_the_order_ingest_upload_patch(session):
    sync(session)
    relevant_calls = [call for call in session.state.request_log if call.split(" ")[1] in
                      ("/api/v1/ingest", "/api/v1/upload", "/api/v1/records/1")]
    assert relevant_calls == ["POST /api/v1/ingest", "POST /api/v1/upload", "PATCH /api/v1/records/1"]


def test_the_log_lines_have_the_go_wording_and_never_leak_content_or_the_key(session):
    sync(session)
    log_text = session.log()
    assert f"file-upload: uploaded notes.md ({session.notes.stat().st_size} bytes) as record #901 attached to #1 (session={SESSION_ID})" in log_text
    assert f"file-refs: attached 2 ref(s) to record #1 (session={SESSION_ID})" in log_text
    assert "what we decided" not in log_text
    assert "anhur_test_key" not in log_text


def test_every_chunk_record_gets_the_same_refs_and_the_upload_anchors_on_the_first(make_provider, fake_anhurdb, session):
    state, base_url = fake_anhurdb
    chunked = make_provider(url=base_url, extra_environment={"ANHUR_MAX_CHUNK_CHARS": "45"})
    chunked._working_directory = lambda: str(session.repository)
    chunked.initialize(session_id=SESSION_ID)
    chunked.sync_turn("u" * 30, "a" * 30, session_id=SESSION_ID, messages=session.messages)
    assert len(state.ingested) == 2
    assert [upload["fields"]["linked_episodic_id"] for upload in state.uploads] == ["1"]
    assert [patch["record_id"] for patch in state.patches] == [1, 2]
    assert state.patches[0]["metadata"] == state.patches[1]["metadata"]


def test_an_upload_failure_still_attaches_the_refs_without_attachment_ids(session):
    session.state.failing_paths.add("/api/v1/upload")
    sync(session)
    assert len(session.state.ingested) == 1
    refs = session.state.patches[0]["metadata"]["file_refs"]
    assert [ref["path"] for ref in refs] == ["notes.md", "app.py"]
    assert all("upload_record_id" not in ref for ref in refs)
    assert "file-upload: NOT uploaded notes.md after 3 attempt(s)" in session.log()


def test_an_accepted_upload_without_a_record_id_is_not_a_pointer(session):
    session.state.upload_response_without_record_id = True
    sync(session)
    assert all("upload_record_id" not in ref for ref in session.state.patches[0]["metadata"]["file_refs"])
    assert "returned no record id" in session.log()


def test_a_patch_failure_neither_queues_nor_raises(session):
    session.state.failing_patch = True
    sync(session)
    assert len(session.state.ingested) == 1
    assert session.provider._queue.list_pending() == []
    assert session.state.patches == []
    assert "file-refs: NOT attached to record #1 after 3 attempt(s)" in session.log()


def test_another_working_directory_uploads_nothing_but_still_records_refs(session):
    other_directory = session.workspace / "elsewhere"
    other_directory.mkdir()
    session.provider._working_directory = lambda: str(other_directory)
    sync(session)
    assert session.state.uploads == []
    refs = session.state.patches[0]["metadata"]["file_refs"]
    assert [ref["path"] for ref in refs] == ["notes.md", "app.py"]
    assert "untrusted_root=1" in session.log()


def test_a_turn_that_is_queued_gets_no_refs_and_no_upload_and_neither_does_its_replay(session):
    session.state.failing_paths.add("/api/v1/ingest")
    sync(session)
    assert session.state.uploads == [] and session.state.patches == []
    assert len(session.provider._queue.list_pending()) == 1
    session.state.failing_paths.clear()
    session.provider.sync_turn("next question", "next answer", session_id=SESSION_ID, messages=None)
    assert session.provider._queue.list_pending() == []  # the old turn drained into AnhurDB...
    assert len(session.state.ingested) == 2
    assert session.state.uploads == [] and session.state.patches == []  # ...with no refs: the file moved on since


def test_a_non_primary_context_writes_nothing_at_all(make_provider, fake_anhurdb, session):
    state, base_url = fake_anhurdb
    cron_provider = make_provider(url=base_url)
    cron_provider._working_directory = lambda: str(session.repository)
    cron_provider.initialize(session_id=SESSION_ID, agent_context="cron")
    cron_provider.sync_turn("u", "a", session_id=SESSION_ID, messages=session.messages)
    assert state.ingested == [] and state.uploads == [] and state.patches == []


def test_no_messages_or_no_edits_means_no_patch_and_no_upload(session):
    sync(session, messages=[{"role": "user", "content": "hi"}, {"role": "assistant", "content": "hello"}])
    session.provider.sync_turn("u", "a", session_id=SESSION_ID)  # messages omitted
    assert len(session.state.ingested) == 2
    assert session.state.uploads == [] and session.state.patches == []


def test_a_file_that_no_longer_exists_is_counted_not_fatal(session):
    session.notes.unlink()
    sync(session)
    assert [ref["path"] for ref in session.state.patches[0]["metadata"]["file_refs"]] == ["app.py"]
    assert "file-refs: 1 edited file(s) not fingerprinted" in session.log()
    assert session.state.uploads == []


def test_relative_paths_resolve_against_the_working_directory_and_are_logged(session):
    relative_messages = turn_messages(tool_call("write_file", {"path": "notes.md"}))
    sync(session, relative_messages)
    assert [ref["path"] for ref in session.state.patches[0]["metadata"]["file_refs"]] == ["notes.md"]
    assert "1 of 1 edited path(s) were relative" in session.log()


def test_a_crash_while_fingerprinting_never_reaches_the_host(session, monkeypatch):
    def explode(*arguments, **keyword_arguments):
        raise RuntimeError("boom while collecting")

    monkeypatch.setattr(load("file_refs_sync"), "collect_edited_file_paths", explode)
    sync(session)
    assert len(session.state.ingested) == 1  # delivery unchanged
    assert session.state.patches == [] and session.provider._queue.list_pending() == []
    assert "file-refs: snapshot failed open, no refs for this turn: RuntimeError: boom while collecting" in session.log()


def test_a_crash_while_publishing_never_reaches_the_host(session, monkeypatch):
    def explode(*arguments, **keyword_arguments):
        raise RuntimeError("boom while uploading")

    monkeypatch.setattr(load("file_refs_sync"), "upload_edited_documents", explode)
    sync(session)
    assert len(session.state.ingested) == 1 and session.provider._queue.list_pending() == []
    assert "file-refs: publish failed open: RuntimeError: boom while uploading" in session.log()


def test_the_ingest_helper_returns_only_the_id_of_the_attempt_that_worked(plugin):
    file_refs_sync = load("file_refs_sync")
    attempts = []

    def flaky_ingest(session_id, chunk):
        attempts.append(1)
        if len(attempts) < 3:
            raise RuntimeError("HTTP 503 try again")
        return 77

    outcome, record_id = file_refs_sync.deliver_capturing_record_id(flaky_ingest, "s", "chunk")
    assert outcome.delivered and record_id == 77
    def refuse_ingest(session_id, chunk):
        raise RuntimeError("HTTP 409 full")

    outcome, record_id = file_refs_sync.deliver_capturing_record_id(refuse_ingest, "session", "chunk")
    assert not outcome.delivered and record_id is None


def test_the_record_id_comes_from_the_first_ingest_record(plugin):
    sdk_results = load("sdk_results")
    class Summary:
        def __init__(self, record_id): self.id = record_id
    class Result:
        def __init__(self, records, record_id=None): self.records, self.id = records, record_id
    assert sdk_results.first_record_id(Result([Summary(5), Summary(6)])) == 5
    assert sdk_results.first_record_id(Result([], 9)) == 9  # the /records door
    assert sdk_results.first_record_id(Result([])) is None
    assert sdk_results.first_record_id(Result([Summary(0)])) is None
    assert sdk_results.first_record_id(None) is None


def test_a_turn_with_one_chunk_queued_gets_no_refs_even_for_the_chunk_that_was_delivered(
    make_provider, fake_anhurdb, session
):
    """Spec: refs only when EVERY chunk was delivered directly (a replayed chunk's file moved on)."""
    state, base_url = fake_anhurdb
    chunked = make_provider(url=base_url, extra_environment={"ANHUR_MAX_CHUNK_CHARS": "45"})
    chunked._working_directory = lambda: str(session.repository)
    chunked.initialize(session_id=SESSION_ID)
    real_ingest = chunked.runtime.ingest_turn
    call_count = []

    def second_chunk_fails(session_id, chunk):
        call_count.append(1)
        if len(call_count) >= 2:
            raise load("sdk_runtime").AnhurRuntimeError("HTTP 500 down")
        return real_ingest(session_id, chunk)

    chunked.runtime.ingest_turn = second_chunk_fails
    chunked.sync_turn("u" * 30, "a" * 30, session_id=SESSION_ID, messages=session.messages)
    assert len(state.ingested) == 1  # the first chunk landed, the second is queued
    assert len(chunked._queue.list_pending()) == 1
    assert state.uploads == [] and state.patches == []
