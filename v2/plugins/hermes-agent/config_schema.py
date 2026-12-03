"""The ``hermes memory setup`` field list.

One domain: the fields the Hermes setup wizard collects for this provider. It moved
out of ``provider.py`` (already past the 300-line house cut) when the file-reference
feature needed room there; behaviour is unchanged.
"""

from __future__ import annotations

from typing import Any, Dict, List, Optional

from .config import AnhurPluginConfig


def build_config_schema(config: Optional[AnhurPluginConfig]) -> List[Dict[str, Any]]:
    """Fields collected by ``hermes memory setup``.

    Every field carries ``env_var``, so the wizard writes them to ``~/.hermes/.env``
    and ``save_config`` stays a no-op — the contract the ABC documents for env-only
    providers. ``config`` may be ``None`` (loading failed): defaults are then empty.
    """
    return [
        {
            "key": "api_key",
            "description": "AnhurDB tenant API key (never the master key)",
            "secret": True,
            "required": True,
            "env_var": "ANHUR_API_KEY",
            "url": "https://anhurdb.yoven.ai",
        },
        {
            "key": "url",
            "description": "AnhurDB endpoint",
            "env_var": "ANHUR_URL",
            "default": config.url if config else "",
        },
        {
            "key": "container",
            "description": (
                "Memory profile (container tag) within the tenant — keep it "
                "stable across sessions"
            ),
            "env_var": "ANHUR_CONTAINER",
            "default": config.container if config else "",
        },
    ]
