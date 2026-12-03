"""The trust rule and the evaluation of UNTRUSTED stored refs.

Mirrors ``file_refs_trust_test.go``, ``file_refs_evaluate_test.go`` and
``file_refs_review_test.go`` of the Go plugin. The home directory is faked the way the
Go tests do (``HOME`` pointed inside the temp workspace) and temp dirs are resolved so
a symlinked ``/tmp`` cannot change a verdict.
"""

from __future__ import annotations

import pytest

from file_refs_helpers import load, make_repository, sha256_of, write_test_file


@pytest.fixture
def trust(plugin):
    return load("file_refs_trust")


@pytest.fixture
def evaluate(plugin):
    return load("file_refs_evaluate")


@pytest.fixture
def make_ref(plugin):
    file_ref_class = load("file_refs").FileRef
    return lambda root, path, content: file_ref_class(root=str(root), path=path, sha256=sha256_of(content))


@pytest.fixture
def workspace(tmp_path, monkeypatch):
    """A resolved temp workspace with HOME pointed at ``<workspace>/home/user``."""
    resolved_workspace = tmp_path.resolve()
    fake_home = resolved_workspace / "home" / "user"
    fake_home.mkdir(parents=True)
    monkeypatch.setenv("HOME", str(fake_home))
    return resolved_workspace


def test_trusts_root_only_where_the_session_works(trust, workspace):
    session_directory = workspace / "projects" / "anhur"
    repository_below = session_directory / "sdk"
    repository_above = workspace / "projects"
    sibling_project = workspace / "projects-other"
    write_test_file(repository_below / "main.go")
    write_test_file(repository_above / ".git" / "HEAD", "ref")
    write_test_file(sibling_project / ".git" / "HEAD", "ref")
    fake_home = str(workspace / "home" / "user")
    cases = [
        ("the working directory itself", str(session_directory), str(session_directory), True),
        ("a directory below the working directory", str(session_directory), str(repository_below), True),
        ("a repository that contains the working directory", str(session_directory), str(repository_above), True),
        ("an ancestor that is not a repository", str(session_directory), str(workspace), False),
        # The case above is refused because the workspace CONTAINS the fake home. This one
        # holds no home and no .git, so only the "must be a repository" rule can refuse it.
        ("an ancestor without .git and without the home in it", str(repository_below), str(session_directory), False),
        ("a sibling project that is a repository", str(session_directory), str(sibling_project), False),
        ("a system directory", str(session_directory), "/etc", False),
        ("a network automount prefix", str(session_directory), "/net/some-host/share", False),
        ("the filesystem root", str(session_directory), "/", False),
        ("the home directory as the working directory", fake_home, fake_home, False),
        ("unknown working directory", "", str(session_directory), False),
        ("relative working directory", "projects/anhur", str(session_directory), False),
    ]
    for case_name, working_directory, root, want_trusted in cases:
        check_run = trust.new_file_ref_check_run(working_directory)
        assert check_run.trusts_root(trust.clean_path(root)) is want_trusted, case_name


def test_evaluation_never_answers_about_a_root_outside_the_working_tree(trust, evaluate, make_ref, workspace):
    session_directory = workspace / "session"
    foreign_repository = workspace / "foreign"
    write_test_file(session_directory / "kept.go")
    write_test_file(foreign_repository / ".git" / "HEAD", "ref")
    write_test_file(foreign_repository / "present.txt", "present")
    refs = [
        make_ref(foreign_repository, "present.txt", "a guess that does not match"),
        make_ref(foreign_repository, "absent.txt", "anything"),
        make_ref("/etc", "hostname", "anything"),
    ]
    check_run = trust.new_file_ref_check_run(str(session_directory))
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(refs, check_run)
    assert stale_files == []  # any answer here is an oracle about a path outside the session
    assert unverifiable_count == 3
    assert check_run.hash_by_path == {}


def test_a_home_or_root_working_directory_trusts_nothing(trust, evaluate, make_ref, workspace):
    fake_home = workspace / "home" / "user"
    write_test_file(fake_home / ".ssh" / "id_ed25519", "private key")
    write_test_file(fake_home / "project" / ".git" / "HEAD", "ref")
    write_test_file(fake_home / "project" / "main.go", "now")
    refs = [
        make_ref(fake_home / ".ssh", "id_ed25519", "guess"),
        make_ref(fake_home / ".ssh", "absent_key", "guess"),
        make_ref(fake_home / "project", "main.go", "before"),
    ]
    for working_directory in (str(fake_home), str(fake_home.parent), "/"):  # home, an ANCESTOR of home ("/home"), "/"
        stale_files, unverifiable_count = evaluate.evaluate_file_refs(refs, trust.new_file_ref_check_run(working_directory))
        assert (stale_files, unverifiable_count) == ([], 3), working_directory
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [refs[2]], trust.new_file_ref_check_run(str(fake_home / "project"))
    )
    assert [(stale.display_path, stale.reason) for stale in stale_files] == [("main.go", "changed")]


def test_a_symlinked_root_that_leaves_the_working_tree_is_not_trusted(trust, evaluate, make_ref, workspace):
    session_directory = workspace / "session"
    outside_directory = workspace / "outside"
    write_test_file(session_directory / "kept.go")
    write_test_file(outside_directory / "secret.txt", "secret")
    escaping_link = session_directory / "link"
    escaping_link.symlink_to(outside_directory)
    check_run = trust.new_file_ref_check_run(str(session_directory))
    assert check_run.trusts_root(str(escaping_link)) is False
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [make_ref(escaping_link, "secret.txt", "guess"), make_ref(escaping_link, "absent.txt", "guess")], check_run
    )
    assert (stale_files, unverifiable_count) == ([], 2)
    assert check_run.hash_by_path == {}


def test_lexical_gate_needs_no_disk(trust):
    check_run = trust.FileRefCheckRun(lexical_anchors=["/nonexistent-anchor/projects/anhur"])
    cases = {
        "/nonexistent-anchor/projects/anhur": True,
        "/nonexistent-anchor/projects/anhur/sdk": True,
        "/nonexistent-anchor/projects": True,
        "/nonexistent-anchor/projects/anhur-other": False,
        "/net/some-host/share": False,
        "/etc": False,
    }
    for root, want_tied in cases.items():
        assert check_run.is_lexically_tied_to_anchor(root) is want_tied, root


def test_an_ancestor_of_home_is_never_a_root(trust, evaluate, make_ref, workspace):
    home_parent = workspace / "home"
    fake_home = home_parent / "user"
    project_directory = fake_home / "project"
    write_test_file(home_parent / ".git" / "HEAD", "ref")
    write_test_file(fake_home / ".ssh" / "id_ed25519", "private key")
    write_test_file(project_directory / "main.go", "now")
    check_run = trust.new_file_ref_check_run(str(project_directory))
    assert check_run.trusts_root(str(home_parent)) is False
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [make_ref(home_parent, "user/.ssh/id_ed25519", "guess"), make_ref(home_parent, "user/.ssh/absent_key", "guess")],
        check_run,
    )
    assert (stale_files, unverifiable_count) == ([], 2)
    # the same directory reached through a symlink INSIDE the project: the text says
    # "below the cwd", the resolved path says "ancestor of home" — the resolved one wins.
    upward_link = project_directory / "uplink"
    upward_link.symlink_to(home_parent)
    assert check_run.trusts_root(str(upward_link)) is False
    stale_files, unverifiable_count = evaluate.evaluate_file_refs([make_ref(project_directory, "main.go", "before")], check_run)
    assert len(stale_files) == 1


def test_the_run_budget_stops_hashing(trust, evaluate, make_ref, workspace):
    repository = make_repository(workspace)
    first_file = write_test_file(repository / "a.txt", "a" * 1000)
    second_file = write_test_file(repository / "b.txt", "b" * 1000)
    refs = [make_ref(repository, "a.txt", "a" * 1000), make_ref(repository, "b.txt", "different")]
    check_run = trust.new_file_ref_check_run(str(repository))
    check_run.remaining_bytes = 1500  # room for ONE of the two 1000-byte files
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(refs, check_run)
    assert stale_files == []  # a.txt matches; b.txt could not be hashed, so it is not "changed"
    assert unverifiable_count == 1
    assert check_run.remaining_bytes == 500
    assert set(check_run.hash_by_path) == {str(first_file)} and str(second_file) not in check_run.hash_by_path
    assert trust.MAX_FILE_REF_HASH_BYTES_PER_RUN == 64 << 20


def test_a_symlink_that_leaves_the_root_is_refused_and_a_root_through_a_symlink_is_accepted(
    trust, evaluate, make_ref, workspace
):
    repository = make_repository(workspace)
    outside_file = write_test_file(workspace / "outside" / "secret.txt", "secret")
    (repository / "linked.txt").symlink_to(outside_file)
    write_test_file(repository / "real.txt", "real")
    check_run = trust.new_file_ref_check_run(str(repository))
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [make_ref(repository, "linked.txt", "secret"), make_ref(repository, "real.txt", "real")], check_run
    )
    assert (stale_files, unverifiable_count) == ([], 1)  # real.txt matches; the escaping link is unverifiable
    assert str(repository / "linked.txt") not in check_run.hash_by_path
    # a root reached through a symlinked path is honest, not an escape
    alias = workspace / "alias"
    alias.symlink_to(repository)
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [make_ref(alias, "real.txt", "changed since")], trust.new_file_ref_check_run(str(alias))
    )
    assert [(stale.display_path, stale.reason) for stale in stale_files] == [("real.txt", "changed")]
    assert unverifiable_count == 0


def test_evaluation_table(trust, evaluate, make_ref, workspace):
    repository = make_repository(workspace)
    write_test_file(repository / "same.txt", "same")
    write_test_file(repository / "edited.txt", "now")
    (repository / "dir").mkdir()
    ref_class = load("file_refs").FileRef
    upper_hash = sha256_of("same").upper()
    cases = [
        ("unchanged", make_ref(repository, "same.txt", "same"), None, 0),
        ("uppercase hash still matches", ref_class(str(repository), "same.txt", upper_hash), None, 0),
        ("changed", make_ref(repository, "edited.txt", "before"), ("edited.txt", "changed"), 0),
        ("removed", make_ref(repository, "gone.txt", "before"), ("gone.txt", "removed"), 0),
        ("a directory is not a file", make_ref(repository, "dir", "x"), None, 1),
        ("traversal", make_ref(repository, "../outside.txt", "x"), None, 1),
        ("absolute path", make_ref(repository, "/etc/passwd", "x"), None, 1),
        ("path naming the root itself", make_ref(repository, ".", "x"), None, 1),
        ("empty path", make_ref(repository, "", "x"), None, 1),
        ("relative root", make_ref("relative/root", "a.txt", "x"), None, 1),
        ("newline in the path", make_ref(repository, "a\nb.txt", "x"), None, 1),
        ("bidi override in the path", make_ref(repository, "a‮b.txt", "x"), None, 1),
        ("over-long path", make_ref(repository, "a" * 201, "x"), None, 1),
        ("short hash", ref_class(str(repository), "same.txt", "abcd"), None, 1),
        ("non-hex hash", ref_class(str(repository), "same.txt", "z" * 64), None, 1),
        ("hash with whitespace", ref_class(str(repository), "same.txt", " " + sha256_of("same")[:63]), None, 1),
        ("root that is not a directory here", make_ref(repository / "same.txt", "x", "x"), None, 1),
    ]
    for case_name, ref, want_stale, want_unverifiable in cases:
        check_run = trust.new_file_ref_check_run(str(repository))
        stale_files, unverifiable_count = evaluate.evaluate_file_refs([ref], check_run)
        got_stale = (stale_files[0].display_path, stale_files[0].reason) if stale_files else None
        assert (got_stale, unverifiable_count) == (want_stale, want_unverifiable), case_name


def test_a_file_over_the_hash_cap_is_unverifiable(trust, evaluate, make_ref, workspace, monkeypatch):
    repository = make_repository(workspace)
    write_test_file(repository / "big.bin", b"a" * 20)
    monkeypatch.setattr(evaluate, "MAX_FILE_REF_HASH_BYTES", 10)
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [make_ref(repository, "big.bin", "different")], trust.new_file_ref_check_run(str(repository))
    )
    assert (stale_files, unverifiable_count) == ([], 1)


def test_each_file_is_hashed_once_per_run(trust, evaluate, make_ref, workspace, monkeypatch):
    repository = make_repository(workspace)
    write_test_file(repository / "shared.txt", "v2")
    hash_calls = []
    # 2026-12-03: the evaluation now hashes through hash_inspected_file (the inspected
    # descriptor) instead of hash_file_sha256 (by name); the counter moved to the run's
    # hash_override seam. What is asserted — ONE hash for three refs — did not change.
    real_hash = evaluate.hash_inspected_file
    check_run = trust.new_file_ref_check_run(str(repository))
    check_run.hash_override = lambda file_path, inspected_info, max_bytes: (
        hash_calls.append(file_path) or real_hash(file_path, inspected_info, max_bytes)
    )
    refs = [make_ref(repository, "shared.txt", "v1"), make_ref(repository, "shared.txt", "v0"), make_ref(repository, "shared.txt", "v2")]
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(refs, check_run)
    assert len(hash_calls) == 1
    assert [stale.reason for stale in stale_files] == ["changed", "changed"]


def test_parse_file_refs_is_defensive(evaluate):
    good_hash = sha256_of("x")
    wire = '{"file_refs": [{"root": "/r", "path": "a.md", "sha256": "%s", "upload_record_id": 7}, {"root": "/r", "path": "b.py", "sha256": "%s"}]}' % (good_hash, good_hash)
    refs = evaluate.parse_file_refs(wire)
    assert [(ref.path, ref.upload_record_id) for ref in refs] == [("a.md", 7), ("b.py", 0)]
    over_cap = '{"file_refs": [%s]}' % ",".join(['{"root": "/r", "path": "p", "sha256": "h"}'] * 60)
    assert len(evaluate.parse_file_refs(over_cap)) == 50
    for unusable in (
        None, 5, "", "not json", "[]", "null", "{}", '{"file_refs": null}', '{"file_refs": "x"}',
        '{"file_refs": [5]}', '{"file_refs": [{"root": 1}]}', '{"file_refs": [{"path": ["a"]}]}',
        '{"file_refs": [{"root": "/r", "upload_record_id": "7"}]}', '{"file_refs": [{"root": "/r", "upload_record_id": true}]}',
        '{"file_refs": [{"root": "/r", "upload_record_id": 1.5}]}',
    ):
        assert evaluate.parse_file_refs(unusable) == [], unusable
    # a missing field decodes to its zero value and is rejected later by validation
    assert evaluate.parse_file_refs('{"file_refs": [{"root": "/r"}]}')[0].path == ""


def test_refs_with_and_without_upload_record_id_roundtrip(plugin):
    file_refs_module = load("file_refs")
    without_upload = file_refs_module.FileRef("/r", "a.py", "h")
    with_upload = file_refs_module.FileRef("/r", "a.md", "h", 41)
    assert list(without_upload.to_wire()) == ["root", "path", "sha256"]
    assert list(with_upload.to_wire()) == ["root", "path", "sha256", "upload_record_id"]


def test_a_refused_root_never_causes_a_symlink_resolution(trust, workspace, monkeypatch):
    """Gate 1 and the home/root early-outs are what keep a stored /net/... from being stat'ed.

    The verdict alone cannot prove that (gate 2 refuses the same roots, just later), so
    the proof is that resolving symlinks — a disk access — is never attempted for them.
    """
    session_directory = workspace / "session"
    write_test_file(session_directory / "kept.go")
    check_run = trust.new_file_ref_check_run(str(session_directory))

    def refuse_resolution(cleaned_path):
        raise AssertionError(f"the disk was consulted for {cleaned_path}")

    monkeypatch.setattr(trust, "resolve_symlinks", refuse_resolution)
    fake_home = str(workspace / "home" / "user")
    for refused_root in ("/net/some-host/share", "/etc", "/", fake_home, str(workspace / "home"), str(workspace / "sibling")):
        assert check_run.trusts_root(refused_root) is False, refused_root
