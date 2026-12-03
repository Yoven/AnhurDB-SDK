"""A stored path is inspected component by component; a symlink below the root is never followed.

Security review of 2026-12-03: ``os.stat`` on the whole path followed a project symlink
out of the root, and "removed" versus silence told the writer of the ref whether a file
OUTSIDE the project existed. These tests mirror ``plugins/core/file_refs_path_walk_test.go``.
"""

from __future__ import annotations

import pytest

from file_refs_helpers import load, sha256_of, write_test_file


@pytest.fixture
def trust(plugin):
    return load("file_refs_trust")


@pytest.fixture
def evaluate(plugin):
    return load("file_refs_evaluate")


@pytest.fixture
def symlinked_repository(tmp_path, monkeypatch):
    """``<workspace>/repo`` with a real directory and three symlinks; ``<workspace>/outside`` has one file.

    ``escape`` leaves the root, ``inner`` stays inside it, ``file-link.txt`` is a file
    that is itself a symlink.
    """
    workspace = tmp_path.resolve()
    fake_home = workspace / "home" / "user"
    fake_home.mkdir(parents=True)
    monkeypatch.setenv("HOME", str(fake_home))
    project_directory = workspace / "projects"
    repository = project_directory / "repo"
    write_test_file(repository / "real" / "file.txt", "inside")
    write_test_file(project_directory / "outside" / "present.txt", "outside")
    (repository / "escape").symlink_to(project_directory / "outside")
    (repository / "inner").symlink_to(repository / "real")
    (repository / "file-link.txt").symlink_to(repository / "real" / "file.txt")
    return project_directory, repository


def _answer(trust, evaluate, working_directory, repository, relative_path, content):
    ref = load("file_refs").FileRef(str(repository), relative_path, sha256_of(content))
    stale_files, unverifiable_count = evaluate.evaluate_file_refs(
        [ref], trust.new_file_ref_check_run(str(working_directory))
    )
    return [(stale_file.display_path, stale_file.reason) for stale_file in stale_files], unverifiable_count


def test_existence_outside_the_root_is_never_revealed_through_a_symlink(trust, evaluate, symlinked_repository):
    """Through a symlink that leaves the root, an existing and a missing file get the SAME answer."""
    working_directory, repository = symlinked_repository

    present_answer = _answer(trust, evaluate, working_directory, repository, "escape/present.txt", "a wrong guess")
    absent_answer = _answer(trust, evaluate, working_directory, repository, "escape/absent.txt", "a wrong guess")
    matching_answer = _answer(trust, evaluate, working_directory, repository, "escape/present.txt", "outside")

    assert absent_answer == ([], 1), "a file missing OUTSIDE the root must be silent (unverifiable), not 'removed'"
    assert present_answer == absent_answer
    assert matching_answer == absent_answer, "a correct hash guess for a file outside the root must not answer differently"


@pytest.mark.parametrize(
    "case_name, relative_path, content, want_stale, want_unverifiable",
    [
        ("a real file that matches", "real/file.txt", "inside", [], 0),
        ("a real file that differs", "real/file.txt", "older", [("real/file.txt", "changed")], 0),
        ("a file gone from a real directory is removed", "real/gone.txt", "x", [("real/gone.txt", "removed")], 0),
        ("a file in a directory that is gone is removed", "gone-dir/gone.txt", "x", [("gone-dir/gone.txt", "removed")], 0),
        ("through a symlink that stays inside the root (the documented price)", "inner/file.txt", "inside", [], 1),
        ("a file that is itself a symlink", "file-link.txt", "inside", [], 1),
        ("a component that is a regular file", "real/file.txt/child", "x", [], 1),
    ],
)
def test_stored_path_walk(
    trust, evaluate, symlinked_repository, case_name, relative_path, content, want_stale, want_unverifiable
):
    working_directory, repository = symlinked_repository

    stale, unverifiable_count = _answer(trust, evaluate, working_directory, repository, relative_path, content)

    assert stale == want_stale, case_name
    assert unverifiable_count == want_unverifiable, case_name
