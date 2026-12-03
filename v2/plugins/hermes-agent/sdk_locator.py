"""Make the AnhurDB SDK importable even when the Hermes environment lost it.

One domain: "where does ``import anhurdb`` come from". Normally from the Python
environment that runs Hermes. When it is NOT installed there, this module looks for
the SDK source that ships in the SAME repository checkout as this plugin
(``<checkout>/v2/python/anhurdb``, two directories above the plugin) and puts that
directory on ``sys.path``.

Junior Tip [why a fallback exists at all — measured 2026-12-03]: Hermes owns its
Python environment and REBUILDS it on its own (a new directory under
``~/.hermes/installs/<id>/environments/`` appeared just by running ``hermes memory
status``). A package installed by hand does not survive the rebuild, and Hermes'
package manager refuses a direct-URL requirement (``pm/plugin_declarations.py``,
``applicable_requirements``: "direct URLs bypass the reviewed package source"), so
the SDK — not on PyPI — cannot be declared in ``plugin.yaml`` either. The result was
memory silently OFF from 2026-11-29 until someone read the plugin log. A plugin
installed as a checkout (or a symlink into one, the documented developer install)
already HAS the SDK two directories away; using it turns "broken after every Hermes
update" into "keeps working".

Junior Tip [append, never prepend; only when the import already failed]: an SDK
installed in the environment always wins — the fallback is consulted only after
``find_spec`` says there is none, and the path goes to the END of ``sys.path`` so it
can never shadow an installed package (the SDK's own dependencies — pydantic,
aiohttp, requests — still come from the environment, which is why they are listed in
``plugin.yaml``).
"""

from __future__ import annotations

import importlib
import importlib.util
import sys
from pathlib import Path
from typing import Optional

SDK_PACKAGE_NAME = "anhurdb"


def bundled_sdk_directory(plugin_file: Optional[str] = None) -> Optional[Path]:
    """Directory to put on ``sys.path`` for the checkout's SDK, or ``None`` when absent.

    The plugin file is RESOLVED first: the documented install is a symlink
    ``~/.hermes/plugins/anhurdb -> <checkout>/v2/plugins/hermes-agent``, and only the
    real location has the SDK beside it. Both markers are required — the package
    itself and the SDK's ``pyproject.toml`` — so an unrelated directory that merely
    happens to be called ``python`` is never added.
    """
    try:
        plugin_directory = Path(plugin_file or __file__).resolve().parent
        candidate_directory = plugin_directory.parents[1] / "python"
        has_package = (candidate_directory / SDK_PACKAGE_NAME / "__init__.py").is_file()
        has_project_file = (candidate_directory / "pyproject.toml").is_file()
    except (OSError, IndexError, RuntimeError, ValueError):
        return None
    return candidate_directory if has_package and has_project_file else None


def ensure_sdk_on_path(plugin_file: Optional[str] = None) -> str:
    """Return where the SDK will be imported from: ``"environment"``, the bundled path, or ``""``.

    ``""`` means the SDK is neither installed nor beside the plugin; the caller then
    reports the install hint. Never raises: this runs inside ``is_available()``, which
    the host calls during discovery.
    """
    try:
        if importlib.util.find_spec(SDK_PACKAGE_NAME) is not None:
            return "environment"
    except (ImportError, ValueError, AttributeError):
        pass  # a broken partial install: fall through to the checkout, then to the hint
    sdk_directory = bundled_sdk_directory(plugin_file)
    if sdk_directory is None:
        return ""
    sdk_path_entry = str(sdk_directory)
    if sdk_path_entry not in sys.path:
        sys.path.append(sdk_path_entry)
        importlib.invalidate_caches()
    return sdk_path_entry
