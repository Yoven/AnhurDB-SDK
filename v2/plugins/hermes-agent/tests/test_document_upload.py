"""Document selection rules and the upload orchestration.

Mirrors ``document_upload_test.go`` and ``document_upload_budget_test.go``. The
orchestration is exercised against an in-memory gateway (no network); the real wire
(multipart form fields, order of calls) is covered end to end in
``test_file_refs_provider.py``.
"""

from __future__ import annotations

import os
import time
from typing import Any, List, Tuple

import pytest

from file_refs_helpers import load, make_repository, sha256_of, write_test_file


@pytest.fixture
def rules(plugin):
    return load("document_upload_rules")


@pytest.fixture
def upload_module(plugin, monkeypatch):
    document_upload = load("document_upload")
    monkeypatch.setattr(document_upload, "pause_between_attempts", lambda seconds: None)
    return document_upload


@pytest.fixture
def make_ref(plugin):
    file_ref_class = load("file_refs").FileRef
    return lambda root, path, content="x": file_ref_class(root=str(root), path=path, sha256=sha256_of(content))


class FakeGateway:
    """Records upload calls; ``behaviour`` decides each result."""

    default_timeout_seconds = 5.0

    def __init__(self, behaviour: Any = None) -> None:
        self.calls: List[Tuple[str, bytes, str, int, float]] = []
        self._behaviour = behaviour

    def upload_document(self, file_name, content, session_id, linked_episodic_id, timeout_seconds) -> int:
        self.calls.append((file_name, content, session_id, linked_episodic_id, timeout_seconds))
        if self._behaviour is not None:
            return self._behaviour(len(self.calls), timeout_seconds)
        return 500 + len(self.calls)


@pytest.fixture
def workspace(tmp_path, monkeypatch):
    resolved_workspace = tmp_path.resolve()
    (resolved_workspace / "home" / "user").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(resolved_workspace / "home" / "user"))
    return resolved_workspace


def test_text_rules_by_reason(rules, make_ref):
    cases = [
        ("notes/spec.md", ""), ("a.MD", ""), ("a.markdown", ""), ("a.txt", ""), ("a.rst", ""), ("a.adoc", ""),
        ("a.pdf", ""), ("a.docx", ""),
        ("main.py", "not_document"), ("README", "not_document"), ("a.md.bak", "not_document"), ("a.json", "not_document"),
        (".notes.md", "hidden_path"), ("docs/.secret-dir/a.md", "hidden_path"), (".md", "hidden_path"),
        ("docs/passwords.md", "secret_name"), ("API_KEY.txt", "secret_name"), ("tokenizer.md", "secret_name"),
        ("my-api-key.md", "secret_name"), ("id_rsa.txt", "secret_name"), ("Credentials.MD", "secret_name"),
        ("private/notes.md", ""),  # only the BASE name is screened for secrets
    ]
    for ref_path, want_reason in cases:
        assert rules.document_skip_reason_before_disk(make_ref("/nonexistent", ref_path)) == want_reason, ref_path


def test_text_rules_return_before_touching_the_disk(rules, make_ref, monkeypatch):
    def refuse_disk(*arguments, **keyword_arguments):
        raise AssertionError("a text-only rule touched the disk")

    for disk_function in ("stat", "lstat", "open", "listdir", "scandir"):
        monkeypatch.setattr(os, disk_function, refuse_disk)
    monkeypatch.setattr(os.path, "lexists", refuse_disk)
    monkeypatch.setattr(os.path, "exists", refuse_disk)
    for ref_path in ("/does/not/exist/a.md", "x/.hidden/a.md", "x/secret.md", "x/code.py"):
        rules.document_skip_reason_before_disk(make_ref("/nonexistent", ref_path))


def test_location_rules(rules, make_ref, workspace):
    trust = load("file_refs_trust")
    repository = make_repository(workspace)
    document = write_test_file(repository / "docs" / "a.md", "text")
    write_test_file(workspace / "outside.md", "text")
    (repository / "escape.md").symlink_to(workspace / "outside.md")
    check_run = trust.new_file_ref_check_run(str(repository))
    assert rules.document_skip_reason_for_location(check_run, make_ref(repository, "docs/a.md")) == (str(document), "")
    assert rules.document_skip_reason_for_location(check_run, make_ref(workspace, "outside.md"))[1] == "untrusted_root"
    assert rules.document_skip_reason_for_location(check_run, make_ref(repository, "escape.md"))[1] == "outside_root"
    assert rules.document_skip_reason_for_location(check_run, make_ref(repository, "../outside.md"))[1] == "outside_root"
    assert rules.document_skip_reason_for_location(trust.new_file_ref_check_run(""), make_ref(repository, "docs/a.md"))[1] == "untrusted_root"


def test_read_document_for_upload(rules, tmp_path):
    document = write_test_file(tmp_path / "a.md", "hello")
    assert rules.read_document_for_upload(str(document), sha256_of("hello"), 100) == (b"hello", "")
    assert rules.read_document_for_upload(str(document), sha256_of("hello").upper(), 100) == (b"hello", "")
    assert rules.read_document_for_upload(str(document), sha256_of("other"), 100) == (None, "changed_since_fingerprint")
    assert rules.read_document_for_upload(str(document), sha256_of("hello"), 4) == (None, "unreadable_or_too_big")
    assert rules.read_document_for_upload(str(tmp_path / "missing.md"), "x", 100) == (None, "unreadable_or_too_big")
    assert rules.read_document_for_upload(str(tmp_path), "x", 100) == (None, "unreadable_or_too_big")
    fifo_path = tmp_path / "pipe.md"
    os.mkfifo(fifo_path)
    assert rules.read_document_for_upload(str(fifo_path), "x", 100) == (None, "unreadable_or_too_big")


def test_the_numeric_constants_are_the_go_ones(rules, upload_module):
    assert rules.MAX_DOCUMENT_UPLOAD_BYTES == 128 * 1024
    assert upload_module.MAX_DOCUMENT_UPLOADS_PER_DELTA == 5
    assert upload_module.DOCUMENT_UPLOAD_PHASE_BUDGET_SECONDS == 10.0
    assert rules.DOCUMENT_EXTENSIONS == {".md", ".markdown", ".txt", ".rst", ".adoc", ".pdf", ".docx"}
    assert rules.SECRET_NAME_FRAGMENTS == (
        "secret", "credential", "password", "passwd", "token", "apikey", "api_key", "api-key", "private", "id_rsa",
    )
    assert rules.DOCUMENT_SKIP_REASONS_IN_ORDER == (
        "not_document", "hidden_path", "secret_name", "untrusted_root", "outside_root", "over_delta_cap",
        "unreadable_or_too_big", "changed_since_fingerprint",
    )


def run_upload(upload_module, gateway, repository, refs, log, *, record_ids=(11, 12), budget=10.0):
    return upload_module.upload_edited_documents(
        gateway, "sess-1", str(repository), list(record_ids), refs, log.append, budget
    )


def test_only_documents_are_uploaded_and_ids_land_on_their_refs(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    write_test_file(repository / "notes.md", "notes")
    write_test_file(repository / "app.py", "code")
    refs = [make_ref(repository, "app.py", "code"), make_ref(repository, "notes.md", "notes")]
    gateway, log = FakeGateway(), []
    result = run_upload(upload_module, gateway, repository, refs, log)
    assert [call[:4] for call in gateway.calls] == [("notes.md", b"notes", "sess-1", 11)]  # anchor = FIRST record
    assert [ref.upload_record_id for ref in result] == [0, 501]
    assert refs[0].upload_record_id == 0  # the input is not mutated
    assert any(line.startswith("file-upload: uploaded notes.md (5 bytes) as record #501 attached to #11") for line in log)


def test_nothing_to_upload_returns_the_refs_unchanged(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    gateway, log = FakeGateway(), []
    refs = [make_ref(repository, "app.py")]
    assert run_upload(upload_module, gateway, repository, refs, log) == refs
    assert run_upload(upload_module, gateway, repository, refs, log, record_ids=()) == refs
    assert run_upload(upload_module, gateway, repository, [], log) == []
    assert gateway.calls == [] and log == []  # a delta of only code does not log on every turn


def test_the_per_delta_cap_and_the_summary_line(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    refs = []
    for document_number in range(7):
        write_test_file(repository / f"d{document_number}.md", f"doc{document_number}")
        refs.append(make_ref(repository, f"d{document_number}.md", f"doc{document_number}"))
    refs.append(make_ref(repository, "code.py"))
    gateway, log = FakeGateway(), []
    result = run_upload(upload_module, gateway, repository, refs, log)
    assert len(gateway.calls) == 5
    assert [ref.upload_record_id > 0 for ref in result] == [True] * 5 + [False] * 3
    assert log[-1] == (
        "file-upload: skipped 3 (not_document=1 hidden_path=0 secret_name=0 untrusted_root=0 outside_root=0 "
        "over_delta_cap=2 unreadable_or_too_big=0 changed_since_fingerprint=0) (session=sess-1)"
    )


def test_a_document_edited_after_the_fingerprint_is_not_uploaded(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    write_test_file(repository / "a.md", "edited later")
    gateway, log = FakeGateway(), []
    result = run_upload(upload_module, gateway, repository, [make_ref(repository, "a.md", "as fingerprinted")], log)
    assert gateway.calls == [] and result[0].upload_record_id == 0
    assert "changed_since_fingerprint=1" in log[-1]


def test_unreadable_documents_spend_their_slot(upload_module, make_ref, workspace, monkeypatch):
    repository = make_repository(workspace)
    monkeypatch.setattr(upload_module, "MAX_DOCUMENT_UPLOAD_BYTES", 5)  # every "too long" file is over it
    refs = []
    for document_number in range(6):
        write_test_file(repository / f"big{document_number}.md", "far too long")
        refs.append(make_ref(repository, f"big{document_number}.md", "far too long"))
    write_test_file(repository / "ok.md", "ok")
    refs.append(make_ref(repository, "ok.md", "ok"))
    gateway, log = FakeGateway(), []
    run_upload(upload_module, gateway, repository, refs, log)
    assert gateway.calls == []  # five slots burned by oversize reads; the rest hit the cap before any read
    assert "unreadable_or_too_big=5" in log[-1] and "over_delta_cap=2" in log[-1]


def test_a_failed_upload_stops_the_phase_and_keeps_going_for_nothing(upload_module, make_ref, workspace):
    from_module = load("sdk_runtime").AnhurRuntimeError
    repository = make_repository(workspace)
    refs = []
    for document_number in range(3):
        write_test_file(repository / f"d{document_number}.md", f"doc{document_number}")
        refs.append(make_ref(repository, f"d{document_number}.md", f"doc{document_number}"))

    def refuse(call_number, timeout_seconds):
        raise from_module("HTTP 500 boom")

    gateway, log = FakeGateway(refuse), []
    result = run_upload(upload_module, gateway, repository, refs, log)
    assert len(gateway.calls) == 3  # ONE file, three attempts; the second file is never tried
    assert {call[0] for call in gateway.calls} == {"d0.md"}
    assert all(ref.upload_record_id == 0 for ref in result)
    assert any(line.startswith("file-upload: NOT uploaded d0.md after 3 attempt(s)") for line in log)


def test_an_accepted_upload_without_a_record_id_is_not_trusted(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    for document_number in range(2):
        write_test_file(repository / f"d{document_number}.md", f"doc{document_number}")
    refs = [make_ref(repository, f"d{number}.md", f"doc{number}") for number in range(2)]
    gateway, log = FakeGateway(lambda call_number, timeout_seconds: 0), []
    result = run_upload(upload_module, gateway, repository, refs, log)
    assert len(gateway.calls) == 1 and all(ref.upload_record_id == 0 for ref in result)  # retrying would duplicate
    assert any("returned no record id" in line for line in log)


def test_the_phase_budget_abandons_a_slow_server(upload_module, make_ref, workspace):
    from_module = load("sdk_runtime").AnhurRuntimeError
    repository = make_repository(workspace)
    refs = []
    for document_number in range(3):
        write_test_file(repository / f"d{document_number}.md", f"doc{document_number}")
        refs.append(make_ref(repository, f"d{document_number}.md", f"doc{document_number}"))

    def hang_until_timeout(call_number, timeout_seconds):
        time.sleep(timeout_seconds)
        raise from_module(f"AnhurDB call timed out after {timeout_seconds:.1f}s")

    gateway, log = FakeGateway(hang_until_timeout), []
    started_at = time.monotonic()
    result = run_upload(upload_module, gateway, repository, refs, log, budget=0.3)
    elapsed_seconds = time.monotonic() - started_at
    assert elapsed_seconds < 1.5, f"the 0.3 s budget did not cut the slow server ({elapsed_seconds:.2f}s)"
    assert gateway.calls[0][4] <= 0.3  # the call's own timeout never exceeds what the budget has left
    assert all(ref.upload_record_id == 0 for ref in result)
    assert any("NOT uploaded d0.md" in line for line in log)


def test_a_path_with_control_characters_never_reaches_the_upload_or_the_log(upload_module, make_ref, workspace):
    repository = make_repository(workspace)
    write_test_file(repository / "evil\nname.md", "text")
    gateway, log = FakeGateway(), []
    result = run_upload(upload_module, gateway, repository, [make_ref(repository, "evil\nname.md", "text")], log)
    assert gateway.calls == [] and result[0].upload_record_id == 0
    assert all("\n" not in line and "evil" not in line for line in log)
    assert "outside_root=1" in log[-1]
