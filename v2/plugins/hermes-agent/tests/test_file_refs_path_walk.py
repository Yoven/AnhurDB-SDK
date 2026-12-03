"""A stored path is inspected component by component; a symlink below the root is never followed.

Security review of 2026-12-03: ``os.stat`` on the whole path followed a project symlink
out of the root, and "removed" versus silence told the writer of the ref whether a file
OUTSIDE the project existed. These tests mirror ``plugins/core/file_refs_path_walk_test.go``.
"""

from __future__ import annotations

import os
import threading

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


@pytest.fixture
def walk(plugin):
    return load("file_refs_path_walk")


def _inspected_real_file(walk, repository):
    inspected_path = str(repository / "real" / "file.txt")
    path_state, inspected_info = walk.inspect_stored_path(str(repository), inspected_path)
    assert path_state == walk.STORED_PATH_PRESENT
    return inspected_path, inspected_info


def test_hash_inspected_file_hashes_the_file_the_walk_saw(walk, symlinked_repository):
    _, repository = symlinked_repository
    inspected_path, inspected_info = _inspected_real_file(walk, repository)

    assert walk.hash_inspected_file(inspected_path, inspected_info, 1 << 20) == sha256_of("inside")


def test_a_file_that_became_a_symlink_after_the_walk_is_refused(walk, symlinked_repository):
    project_directory, repository = symlinked_repository
    inspected_path, inspected_info = _inspected_real_file(walk, repository)
    os.remove(inspected_path)
    os.symlink(project_directory / "outside" / "present.txt", inspected_path)

    with pytest.raises(OSError):
        walk.hash_inspected_file(inspected_path, inspected_info, 1 << 20)


def test_a_directory_swapped_for_a_symlink_after_the_walk_is_refused(walk, symlinked_repository):
    project_directory, repository = symlinked_repository
    inspected_path, inspected_info = _inspected_real_file(walk, repository)
    write_test_file(project_directory / "outside" / "file.txt", "outside twin")
    os.rename(repository / "real", repository / "real-moved")
    os.symlink(project_directory / "outside", repository / "real")

    with pytest.raises(OSError):
        walk.hash_inspected_file(inspected_path, inspected_info, 1 << 20)


def test_a_name_that_became_a_fifo_is_refused_at_once(walk, symlinked_repository):
    _, repository = symlinked_repository
    inspected_path, inspected_info = _inspected_real_file(walk, repository)
    os.remove(inspected_path)
    os.mkfifo(inspected_path)
    outcome = []

    def hash_the_fifo():
        try:
            outcome.append(walk.hash_inspected_file(inspected_path, inspected_info, 1 << 20))
        except OSError as hash_error:
            outcome.append(hash_error)

    hashing_thread = threading.Thread(target=hash_the_fifo, daemon=True)
    hashing_thread.start()
    hashing_thread.join(timeout=5)

    assert not hashing_thread.is_alive(), "opening a FIFO blocked: the turn would hang"
    assert isinstance(outcome[0], OSError), "a FIFO was hashed"


def test_evaluation_refuses_a_file_swapped_between_the_walk_and_the_hash(trust, evaluate, walk, symlinked_repository):
    """The outside file has the EXPECTED hash; the swapped file must still be unverifiable."""
    project_directory, repository = symlinked_repository
    swapped_path = str(repository / "real" / "file.txt")
    check_run = trust.new_file_ref_check_run(str(project_directory))
    swap_ran = []

    def swap_then_hash(file_path, inspected_info, max_bytes):
        swap_ran.append(file_path)
        os.remove(swapped_path)
        os.symlink(project_directory / "outside" / "present.txt", swapped_path)
        return walk.hash_inspected_file(file_path, inspected_info, max_bytes)

    check_run.hash_override = swap_then_hash
    ref = load("file_refs").FileRef(str(repository), "real/file.txt", sha256_of("outside"))

    stale_files, unverifiable_count = evaluate.evaluate_file_refs([ref], check_run)

    assert swap_ran, "the evaluation did not hash through the inspected-file path: the swap never ran"
    assert (stale_files, unverifiable_count) == ([], 1)
