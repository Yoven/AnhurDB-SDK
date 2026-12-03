"""Shared helpers for the file-reference tests (plain functions, no fixtures).

One domain: building temp workspaces, host-shaped messages and expected values so the
four ``test_file_refs_*`` / ``test_document_*`` modules read like the Go tests they
mirror (``file_refs_*_test.go``, ``document_upload_*_test.go``). The plugin modules are
looked up in ``sys.modules`` under the synthetic package name the host (and
``conftest._load_plugin_package``) uses.
"""

from __future__ import annotations

import hashlib
import json
import sys
from pathlib import Path
from types import ModuleType, SimpleNamespace
from typing import Any, Dict, List, Optional

PLUGIN_PACKAGE_NAME = "_hermes_user_memory.anhurdb"


def load(module_name: str) -> ModuleType:
    """The plugin submodule ``module_name`` (the ``plugin`` fixture must have run)."""
    return sys.modules[f"{PLUGIN_PACKAGE_NAME}.{module_name}"]


def write_test_file(file_path: Path, text: Any = "content") -> Path:
    """Create ``file_path`` (and parents) with text or bytes; return it."""
    file_path.parent.mkdir(parents=True, exist_ok=True)
    if isinstance(text, bytes):
        file_path.write_bytes(text)
    else:
        file_path.write_text(text, encoding="utf-8")
    return file_path


def sha256_of(content: Any) -> str:
    """Lowercase hex sha256 of text or bytes."""
    content_bytes = content if isinstance(content, bytes) else content.encode("utf-8")
    return hashlib.sha256(content_bytes).hexdigest()


def tool_call(tool_name: str, arguments: Any, *, as_object: bool = False, arguments_as_json: bool = True) -> Any:
    """One OpenAI-style tool call, as a dict or as an attribute object."""
    argument_value = json.dumps(arguments) if arguments_as_json and isinstance(arguments, dict) else arguments
    if as_object:
        return SimpleNamespace(function=SimpleNamespace(name=tool_name, arguments=argument_value))
    return {"id": "call_1", "type": "function", "function": {"name": tool_name, "arguments": argument_value}}


def turn_messages(*tool_calls: Any, earlier_turn_calls: Optional[List[Any]] = None) -> List[Dict[str, Any]]:
    """A conversation whose LAST user message is followed by one assistant message with the calls."""
    messages: List[Dict[str, Any]] = [{"role": "user", "content": "first request"}]
    if earlier_turn_calls:
        messages.append({"role": "assistant", "content": None, "tool_calls": list(earlier_turn_calls)})
        messages.append({"role": "tool", "content": "ok"})
    messages.append({"role": "user", "content": "current request"})
    messages.append({"role": "assistant", "content": None, "tool_calls": list(tool_calls)})
    messages.append({"role": "tool", "content": "ok"})
    messages.append({"role": "assistant", "content": "done"})
    return messages


def make_repository(workspace: Path, name: str = "repo") -> Path:
    """A directory with a ``.git`` directory, i.e. a repository root."""
    repository = workspace / name
    (repository / ".git").mkdir(parents=True)
    (repository / ".git" / "HEAD").write_text("ref: refs/heads/main\n")
    return repository
