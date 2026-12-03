"""Which files did THIS turn edit? Reading the host's ``messages`` list.

One domain: turning the OpenAI-style conversation the Hermes host hands to
``sync_turn`` into the absolute paths the assistant edited in the current turn.
The Go plugin reads Claude Code transcript lines (``collectEditedFilePaths``);
the host contract differs, so only THIS module differs — everything downstream
(fingerprint, trust, upload, patch) is shared.

Host facts (``tools/file_tools.py``): the file-editing tools are ``write_file``
and ``patch``; both carry the target in ``path``. A ``patch`` in V4A mode has no
``path`` (the paths live inside the patch text) and is skipped: reading them
would mean parsing a patch language for one bit of metadata.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Sequence

from .file_refs_paths import clean_path

# Tool name -> the argument holding the path. Read/search/terminal tools never
# appear here: reading does not make a memory stale, and a shell command's side
# effects cannot be attributed to a path.
EDIT_TOOL_PATH_KEYS: Dict[str, str] = {"write_file": "path", "patch": "path"}


@dataclass
class CollectedPaths:
    """Result of one collection: the paths plus counters for the log line."""

    paths: List[str] = field(default_factory=list)
    relative_count: int = 0  # how many collected paths were relative (resolved against the cwd)
    unresolved_count: int = 0  # relative paths dropped because the cwd was unknown


def _read_field(container: Any, field_name: str) -> Any:
    """``container[field_name]`` for dicts, attribute access for objects, else ``None``.

    Junior Tip [dict OR object]: the host builds tool calls as plain dicts, but
    SDK clients return objects with the same attributes. Supporting both here
    keeps the rule "never raise on a malformed call" in one place.
    """
    if isinstance(container, dict):
        return container.get(field_name)
    try:
        return getattr(container, field_name, None)
    except (AttributeError, TypeError, ValueError):
        return None


def _current_turn_tool_calls(messages: Sequence[Any]) -> List[Any]:
    """Tool calls of assistant messages AFTER the last ``role == "user"`` message.

    Junior Tip [only the current turn]: ``messages`` is the WHOLE conversation.
    Reading all of it would attach every file of every earlier turn to this
    turn's records, and the memory of turn 3 would be "flagged" by turn 1's edit.
    """
    last_user_index = -1
    for message_index, message in enumerate(messages):
        if _read_field(message, "role") == "user":
            last_user_index = message_index
    tool_calls: List[Any] = []
    for message in messages[last_user_index + 1 :]:
        if _read_field(message, "role") != "assistant":
            continue
        message_tool_calls = _read_field(message, "tool_calls")
        if isinstance(message_tool_calls, (list, tuple)):
            tool_calls.extend(message_tool_calls)
    return tool_calls


def _edited_path_of_tool_call(tool_call: Any) -> Optional[str]:
    """The raw ``path`` argument of an edit tool call, or ``None`` (not an edit, or malformed)."""
    function_part = _read_field(tool_call, "function")
    tool_name = _read_field(function_part, "name")
    if not isinstance(tool_name, str) or tool_name not in EDIT_TOOL_PATH_KEYS:
        return None
    raw_arguments = _read_field(function_part, "arguments")
    if isinstance(raw_arguments, str):
        try:
            raw_arguments = json.loads(raw_arguments)
        except ValueError:
            return None
    if not isinstance(raw_arguments, dict):
        return None
    edited_path = raw_arguments.get(EDIT_TOOL_PATH_KEYS[tool_name])
    if not isinstance(edited_path, str) or not edited_path or "\x00" in edited_path:
        return None
    return edited_path


def collect_edited_file_paths(messages: Optional[Sequence[Any]], working_directory: str) -> CollectedPaths:
    """Absolute, cleaned, de-duplicated edited paths of the current turn, first-seen order.

    ``~`` is expanded; a relative path is resolved against ``working_directory``
    (the host resolves relative tool paths against the workspace root, falling
    back to the process cwd — ``tools/file_tools_paths.py:_resolve_base_dir``).

    Junior Tip [relative paths are a guess, so they are COUNTED]: the provider
    cannot know the workspace root the host used; the cwd is right for a local
    backend and wrong for a remote one. Counting how many paths needed the guess
    makes that rate visible in the log instead of silently trusted.
    """
    collected = CollectedPaths()
    if not isinstance(messages, (list, tuple)):
        return collected
    seen_paths = set()
    for tool_call in _current_turn_tool_calls(messages):
        raw_path = _edited_path_of_tool_call(tool_call)
        if raw_path is None:
            continue
        expanded_path = os.path.expanduser(raw_path) if raw_path.startswith("~") else raw_path
        was_relative = not os.path.isabs(expanded_path)
        if was_relative:
            if not os.path.isabs(working_directory):
                collected.unresolved_count += 1
                continue
            expanded_path = os.path.join(working_directory, expanded_path)
        cleaned = clean_path(expanded_path)
        if cleaned in seen_paths:
            continue
        seen_paths.add(cleaned)
        collected.paths.append(cleaned)
        if was_relative:
            collected.relative_count += 1
    return collected
