"""Collection of edited paths from host messages, and fingerprinting.

Mirrors ``TestCollectEditedFilePaths``, ``TestFindRepositoryRoot``,
``TestFingerprintEditedFiles`` and ``TestHashFileSHA256`` of the Go plugin, adapted to
the Hermes host contract (``messages`` with OpenAI-style tool calls).
"""

from __future__ import annotations

import os

import pytest

from file_refs_helpers import load, make_repository, sha256_of, tool_call, turn_messages, write_test_file


@pytest.fixture
def collect(plugin):
    return load("file_refs_collect").collect_edited_file_paths


def test_dict_and_object_calls_with_json_string_and_dict_arguments(collect):
    messages = turn_messages(
        tool_call("write_file", {"path": "/work/a.py", "content": "x"}),
        tool_call("patch", {"path": "/work/b.py"}, as_object=True),
        tool_call("write_file", {"path": "/work/c.py"}, arguments_as_json=False),
        tool_call("patch", {"path": "/work/d.py"}, as_object=True, arguments_as_json=False),
    )
    assert collect(messages, "/work").paths == ["/work/a.py", "/work/b.py", "/work/c.py", "/work/d.py"]


def test_only_the_current_turn_is_read(collect):
    messages = turn_messages(
        tool_call("write_file", {"path": "/work/now.py"}),
        earlier_turn_calls=[tool_call("write_file", {"path": "/work/before.py"})],
    )
    assert collect(messages, "/work").paths == ["/work/now.py"]


def test_paths_are_cleaned_and_deduplicated_in_first_seen_order(collect):
    messages = turn_messages(
        tool_call("write_file", {"path": "/work/b.py"}),
        tool_call("write_file", {"path": "/work/a.py"}),
        tool_call("patch", {"path": "/work/x/../b.py"}),
        tool_call("patch", {"path": "//work//a.py"}),
    )
    assert collect(messages, "/work").paths == ["/work/b.py", "/work/a.py"]


def test_relative_paths_resolve_against_the_working_directory_and_are_counted(collect):
    messages = turn_messages(
        tool_call("write_file", {"path": "src/a.py"}),
        tool_call("write_file", {"path": "./b.py"}),
        tool_call("write_file", {"path": "/abs/c.py"}),
    )
    collected = collect(messages, "/work/project")
    assert collected.paths == ["/work/project/src/a.py", "/work/project/b.py", "/abs/c.py"]
    assert collected.relative_count == 2
    assert collected.unresolved_count == 0


def test_relative_paths_without_a_working_directory_are_dropped_and_counted(collect):
    messages = turn_messages(tool_call("write_file", {"path": "a.py"}), tool_call("write_file", {"path": "/abs/b.py"}))
    for unusable_directory in ("", "relative/dir"):
        collected = collect(messages, unusable_directory)
        assert collected.paths == ["/abs/b.py"]
        assert collected.unresolved_count == 1


def test_tilde_is_expanded_through_home(collect, monkeypatch, tmp_path):
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    collected = collect(turn_messages(tool_call("write_file", {"path": "~/notes/a.md"})), "/work")
    assert collected.paths == [str(tmp_path / "home" / "notes" / "a.md")]
    assert collected.relative_count == 0


def test_a_v4a_patch_without_a_path_is_skipped(collect):
    v4a_call = tool_call("patch", {"mode": "patch", "patch": "*** Begin Patch\n*** Update File: a.py\n*** End Patch"})
    assert collect(turn_messages(v4a_call, tool_call("write_file", {"path": "/work/ok.py"})), "/work").paths == ["/work/ok.py"]


def test_tools_that_do_not_edit_are_ignored(collect):
    messages = turn_messages(
        tool_call("read_file", {"path": "/work/a.py"}),
        tool_call("terminal", {"command": "echo hi > /work/b.py"}),
        tool_call("search_files", {"path": "/work"}),
    )
    assert collect(messages, "/work").paths == []


@pytest.mark.parametrize(
    "malformed_call",
    [
        None,
        42,
        "write_file",
        {},
        {"function": None},
        {"function": {"name": "write_file"}},
        {"function": {"name": "write_file", "arguments": "{not json"}},
        {"function": {"name": "write_file", "arguments": "[1, 2]"}},
        {"function": {"name": "write_file", "arguments": 7}},
        {"function": {"name": "write_file", "arguments": {"path": 5}}},
        {"function": {"name": "write_file", "arguments": {"path": ""}}},
        {"function": {"name": "write_file", "arguments": {"path": "/work/nul\x00.py"}}},
        {"function": {"name": ["write_file"], "arguments": {"path": "/work/a.py"}}},
    ],
)
def test_malformed_calls_are_ignored_never_raised(collect, malformed_call):
    messages = turn_messages(malformed_call, tool_call("write_file", {"path": "/work/ok.py"}))
    assert collect(messages, "/work").paths == ["/work/ok.py"]


@pytest.mark.parametrize("messages", [None, [], "text", 5, [None], [{"role": "assistant", "tool_calls": None}]])
def test_unusable_messages_collect_nothing(collect, messages):
    assert collect(messages, "/work").paths == []


def test_only_assistant_messages_carry_edits(collect):
    messages = [
        {"role": "user", "content": "go"},
        {"role": "tool", "tool_calls": [tool_call("write_file", {"path": "/work/forged.py"})]},
        {"role": "assistant", "tool_calls": [tool_call("write_file", {"path": "/work/real.py"})]},
    ]
    assert collect(messages, "/work").paths == ["/work/real.py"]


# -- repository root and fingerprint ----------------------------------------


def test_repository_root_is_the_nearest_dot_git_directory(plugin, tmp_path, monkeypatch):
    paths_module = load("file_refs_paths")
    workspace = tmp_path.resolve()
    repository = make_repository(workspace)
    nested_file = write_test_file(repository / "pkg" / "deep" / "a.py")
    assert paths_module.find_repository_root(str(nested_file)) == str(repository)
    # No ancestor holds .git (forced, so a stray .git above /tmp cannot change the result).
    monkeypatch.setattr(paths_module.os.path, "lexists", lambda candidate: False)
    assert paths_module.find_repository_root(str(nested_file)) == ""


def test_dot_git_may_be_a_file(plugin, tmp_path):
    workspace = tmp_path.resolve()
    worktree = workspace / "worktree"
    write_test_file(worktree / ".git", "gitdir: /elsewhere\n")
    edited_file = write_test_file(worktree / "src" / "a.py", "print(1)")
    refs, skipped_count = load("file_refs").fingerprint_edited_files([str(edited_file)])
    assert skipped_count == 0
    assert (refs[0].root, refs[0].path) == (str(worktree), "src/a.py")


def test_fingerprint_records_root_slash_path_and_lowercase_sha(plugin, tmp_path):
    workspace = tmp_path.resolve()
    repository = make_repository(workspace)
    edited_file = write_test_file(repository / "pkg" / "a.py", "hello")
    refs, skipped_count = load("file_refs").fingerprint_edited_files([str(edited_file)])
    assert skipped_count == 0
    assert refs[0].to_wire() == {"root": str(repository), "path": "pkg/a.py", "sha256": sha256_of("hello")}
    assert refs[0].sha256 == refs[0].sha256.lower()


def test_without_a_repository_the_root_is_the_file_directory(plugin, tmp_path, monkeypatch):
    file_refs_module = load("file_refs")
    isolated = tmp_path.resolve() / "isolated"
    edited_file = write_test_file(isolated / "a.txt", "x")
    monkeypatch.setattr(file_refs_module, "find_repository_root", lambda file_path: "")
    refs, skipped_count = file_refs_module.fingerprint_edited_files([str(edited_file)])
    assert (refs[0].root, refs[0].path) == (str(isolated), "a.txt")


def test_fingerprint_skips_missing_directories_and_fifos_without_hanging(plugin, tmp_path):
    workspace = tmp_path.resolve()
    real_file = write_test_file(workspace / "real.py", "ok")
    fifo_path = workspace / "pipe"
    os.mkfifo(fifo_path)
    refs, skipped_count = load("file_refs").fingerprint_edited_files(
        [str(workspace / "missing.py"), str(workspace), str(fifo_path), str(real_file)]
    )
    assert [ref.path for ref in refs] == ["real.py"]
    assert skipped_count == 3


def test_fingerprint_caps_at_fifty_refs(plugin, tmp_path):
    workspace = tmp_path.resolve()
    file_refs_module = load("file_refs")
    file_paths = [str(write_test_file(workspace / f"f{file_number:03d}.txt", str(file_number))) for file_number in range(53)]
    refs, skipped_count = file_refs_module.fingerprint_edited_files(file_paths)
    assert file_refs_module.MAX_FILE_REFS_PER_DELTA == 50
    assert len(refs) == 50 and skipped_count == 3


def test_hash_cap_boundaries(plugin, tmp_path):
    file_refs_module = load("file_refs")
    assert file_refs_module.MAX_FILE_REF_HASH_BYTES == 32 << 20
    exact_file = write_test_file(tmp_path / "exact.bin", b"a" * 10)
    assert file_refs_module.hash_file_sha256_with_limit(str(exact_file), 10) == sha256_of(b"a" * 10)
    over_file = write_test_file(tmp_path / "over.bin", b"a" * 11)
    with pytest.raises(OSError, match="hashing cap"):
        file_refs_module.hash_file_sha256_with_limit(str(over_file), 10)
    with pytest.raises(OSError, match="not a regular file"):
        file_refs_module.hash_file_sha256_with_limit(str(tmp_path), 10)
    with pytest.raises(OSError):
        file_refs_module.hash_file_sha256_with_limit(str(tmp_path / "missing"), 10)


def test_a_file_that_grows_while_being_read_is_refused(plugin, tmp_path, monkeypatch):
    """stat said 5 bytes (under the cap of 8); the content turned out to be longer."""
    file_refs_module = load("file_refs")
    growing_file = write_test_file(tmp_path / "grow.bin", b"a" * 20)
    real_stat = os.stat

    class SmallStat:
        st_mode = real_stat(growing_file).st_mode
        st_size = 5

    monkeypatch.setattr(file_refs_module.os, "stat", lambda file_path: SmallStat)
    monkeypatch.setattr(file_refs_module.os, "fstat", lambda descriptor: SmallStat)
    with pytest.raises(OSError, match="grew past"):
        file_refs_module.hash_file_sha256_with_limit(str(growing_file), 8)
