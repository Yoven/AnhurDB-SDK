"""``sdk_locator`` — where ``import anhurdb`` comes from when the environment lost it.

Junior Tip [what these tests protect]: Hermes rebuilds its Python environment on its
own and a hand-installed SDK does not survive it; memory was OFF from 2026-11-29 to
2026-12-03 because of that. The fallback to the checkout's SDK is what keeps memory
alive, and its two safety properties are (1) an installed SDK always wins and (2) the
fallback path is appended, never prepended.
"""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

from file_refs_helpers import load


def _lay_out_checkout(checkout_root: Path, *, with_project_file: bool = True) -> Path:
    """Create ``<root>/v2/plugins/hermes-agent/provider.py`` and the SDK beside it."""
    plugin_directory = checkout_root / "v2" / "plugins" / "hermes-agent"
    plugin_directory.mkdir(parents=True)
    plugin_file = plugin_directory / "provider.py"
    plugin_file.write_text("# plugin\n", encoding="utf-8")
    sdk_package = checkout_root / "v2" / "python" / "anhurdb"
    sdk_package.mkdir(parents=True)
    (sdk_package / "__init__.py").write_text("# sdk\n", encoding="utf-8")
    if with_project_file:
        (checkout_root / "v2" / "python" / "pyproject.toml").write_text("[tool.poetry]\n", encoding="utf-8")
    return plugin_file


@pytest.fixture
def locator(plugin):
    return load("sdk_locator")


@pytest.fixture
def restored_sys_path():
    """Give each test its own copy of ``sys.path`` and put the original back."""
    original_path = list(sys.path)
    yield
    sys.path[:] = original_path


def test_the_checkout_sdk_is_found_beside_the_plugin(locator, tmp_path):
    plugin_file = _lay_out_checkout(tmp_path.resolve())

    assert locator.bundled_sdk_directory(str(plugin_file)) == tmp_path.resolve() / "v2" / "python"


def test_a_symlinked_install_resolves_to_the_real_checkout(locator, tmp_path):
    """The documented developer install: ``~/.hermes/plugins/anhurdb -> <checkout>/…``."""
    checkout_root = tmp_path.resolve() / "checkout"
    plugin_file = _lay_out_checkout(checkout_root)
    hermes_plugins = tmp_path.resolve() / "hermes-home" / "plugins"
    hermes_plugins.mkdir(parents=True)
    (hermes_plugins / "anhurdb").symlink_to(plugin_file.parent)

    found_directory = locator.bundled_sdk_directory(str(hermes_plugins / "anhurdb" / "provider.py"))

    assert found_directory == checkout_root / "v2" / "python"


def test_a_directory_without_the_sdk_markers_is_never_used(locator, tmp_path):
    without_project_file = _lay_out_checkout(tmp_path.resolve() / "no-pyproject", with_project_file=False)
    standalone_plugin = tmp_path.resolve() / "standalone" / "plugins" / "anhurdb"
    standalone_plugin.mkdir(parents=True)

    assert locator.bundled_sdk_directory(str(without_project_file)) is None
    assert locator.bundled_sdk_directory(str(standalone_plugin / "provider.py")) is None


def test_an_installed_sdk_always_wins(locator, tmp_path, monkeypatch, restored_sys_path):
    plugin_file = _lay_out_checkout(tmp_path.resolve())
    monkeypatch.setattr(locator.importlib.util, "find_spec", lambda package_name: object())
    path_before = list(sys.path)

    assert locator.ensure_sdk_on_path(str(plugin_file)) == "environment"
    assert sys.path == path_before, "an installed SDK must leave sys.path untouched"


def test_a_missing_sdk_falls_back_to_the_checkout_at_the_end_of_the_path(
    locator, tmp_path, monkeypatch, restored_sys_path
):
    plugin_file = _lay_out_checkout(tmp_path.resolve())
    monkeypatch.setattr(locator.importlib.util, "find_spec", lambda package_name: None)
    expected_entry = str(tmp_path.resolve() / "v2" / "python")

    assert locator.ensure_sdk_on_path(str(plugin_file)) == expected_entry
    assert sys.path[-1] == expected_entry, "the fallback must be APPENDED so it can never shadow a package"
    assert locator.ensure_sdk_on_path(str(plugin_file)) == expected_entry
    assert sys.path.count(expected_entry) == 1, "a second call must not add the entry again"


def test_no_sdk_anywhere_answers_empty_and_changes_nothing(locator, tmp_path, monkeypatch, restored_sys_path):
    standalone_plugin = tmp_path.resolve() / "standalone" / "plugins" / "anhurdb"
    standalone_plugin.mkdir(parents=True)
    monkeypatch.setattr(locator.importlib.util, "find_spec", lambda package_name: None)
    path_before = list(sys.path)

    assert locator.ensure_sdk_on_path(str(standalone_plugin / "provider.py")) == ""
    assert sys.path == path_before


def test_a_broken_lookup_never_raises(locator, tmp_path, monkeypatch, restored_sys_path):
    def exploding_find_spec(package_name):
        raise ValueError("anhurdb.__spec__ is None")

    monkeypatch.setattr(locator.importlib.util, "find_spec", exploding_find_spec)
    plugin_file = _lay_out_checkout(tmp_path.resolve())

    assert locator.ensure_sdk_on_path(str(plugin_file)) == str(tmp_path.resolve() / "v2" / "python")
