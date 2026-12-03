"""The ``MemoryProvider`` base class the provider inherits from.

One domain: pick the host's real base class when the Hermes runtime is importable, a
loud stand-in otherwise. It moved out of ``provider.py`` (already past the 300-line
house cut) without any change of behaviour; ``provider`` re-exports both names so
``provider.USING_FALLBACK_BASE`` keeps working for the tests and ``is_available()``.
"""

from __future__ import annotations

try:
    from agent.memory_provider import MemoryProvider as _MemoryProviderBase

    USING_FALLBACK_BASE = False
except Exception:  # noqa: BLE001 — running outside the Hermes runtime

    class _MemoryProviderBase:  # type: ignore[no-redef]
        """Stand-in base used when the Hermes runtime is not importable.

        Junior Tip [por que existe um fallback, e por que ele GRITA se for
        usado dentro do Hermes]: este plugin mora no repositório do SDK do
        AnhurDB, onde ``agent.memory_provider`` não existe — sem o fallback,
        não haveria como testar o provider fora do host, e um plugin sem teste
        é o plugin que passou 12,8 dias quebrado. Mas um fallback silencioso é
        pior que o problema: se o host renomear o módulo, herdaríamos de um
        stub, ``issubclass(attr, MemoryProvider)`` falharia no loader e o
        provider sumiria de novo em silêncio. Por isso ``is_available()``
        detecta "estou rodando dentro do Hermes com a base errada" e reporta
        ALTO.
        """

    USING_FALLBACK_BASE = True
