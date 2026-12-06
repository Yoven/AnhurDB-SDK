"""The acervo scope names and the local ``specializations`` check (ADR-0048).

One domain in one sentence: the two read-only scope values and the rule that
``specializations`` is valid only with them. A leaf module (imports only the error type) so
both ``search.py`` and ``acervo.py`` can use it without a circular import. Parity: Go
``client/acervo.go`` validateSpecializationsForScope, TypeScript ``src/acervo.ts``.
"""

import datetime
import re
from typing import List, Optional, Sequence

from .exceptions import AnhurError

#: Reads ONLY the integrator acervo (L4).
SEARCH_SCOPE_PUBLIC_LIBRARY = "public_library"
#: Reads L2 + L3 exactly as ``shared_all`` does, plus the L4.
SEARCH_SCOPE_LIBRARY_ALL = "library_all"


def validate_specializations(
    scope: str, specializations: Optional[Sequence[str]]
) -> List[str]:
    """Return the list to put on the wire ([] = omit), or raise before any request.

    ``specializations`` outside ``public_library`` / ``library_all`` is refused locally,
    exactly as the server refuses it (400): ignoring it would let a caller believe it had
    narrowed a search it had not. A blank name is refused too.

    Raises:
        AnhurError: ``INVALID_PARAM: ...`` (invalid_request, not retryable).
    """
    if not specializations:
        return []
    if isinstance(specializations, str):
        raise AnhurError(
            "INVALID_PARAM: 'specializations' must be a list of names, not a string",
            kind=AnhurError.KIND_INVALID_REQUEST,
        )
    if scope not in (SEARCH_SCOPE_PUBLIC_LIBRARY, SEARCH_SCOPE_LIBRARY_ALL):
        raise AnhurError(
            f"INVALID_PARAM: 'specializations' is only valid with scope "
            f"{SEARCH_SCOPE_PUBLIC_LIBRARY!r} or {SEARCH_SCOPE_LIBRARY_ALL!r}",
            kind=AnhurError.KIND_INVALID_REQUEST,
        )
    names = list(specializations)
    if any(not isinstance(name, str) or not name.strip() for name in names):
        raise AnhurError(
            "INVALID_PARAM: 'specializations' must not contain an empty name",
            kind=AnhurError.KIND_INVALID_REQUEST,
        )
    return names

_ACERVO_AS_OF_SHAPE = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}")


def validate_acervo_as_of(scope: str, acervo_as_of: Optional[str]) -> str:
    """Return the day to put on the wire ("" = omit), or raise before any request.

    Mirrors the server's ``ParseAcervoAsOf`` (ADR-0049 §9): strict ``YYYY-MM-DD`` (no
    trimming, no timestamps, no one-digit months), year 1900..2099, and only with the two
    acervo scopes. Empty/None = omit (the server then uses today).

    Junior Tip [not ``as_of``]: ``as_of`` is an RFC3339 instant for the store legs; this is a
    calendar day for the L4 leg only. Never merge them.

    Raises:
        AnhurError: ``INVALID_PARAM: ...`` (invalid_request, not retryable).
    """
    if acervo_as_of is None or acervo_as_of == "":
        return ""
    if scope not in (SEARCH_SCOPE_PUBLIC_LIBRARY, SEARCH_SCOPE_LIBRARY_ALL):
        raise AnhurError(
            f"INVALID_PARAM: 'acervo_as_of' is only valid with scope "
            f"{SEARCH_SCOPE_PUBLIC_LIBRARY!r} or {SEARCH_SCOPE_LIBRARY_ALL!r}",
            kind=AnhurError.KIND_INVALID_REQUEST,
        )
    problem = "INVALID_PARAM: 'acervo_as_of' must be a day in the form YYYY-MM-DD"
    if not isinstance(acervo_as_of, str) or _ACERVO_AS_OF_SHAPE.fullmatch(acervo_as_of) is None:
        raise AnhurError(problem, kind=AnhurError.KIND_INVALID_REQUEST)
    try:
        datetime.date.fromisoformat(acervo_as_of)
    except ValueError:
        raise AnhurError(problem, kind=AnhurError.KIND_INVALID_REQUEST) from None
    if not 1900 <= int(acervo_as_of[:4]) <= 2099:
        raise AnhurError(
            "INVALID_PARAM: 'acervo_as_of' year must be between 1900 and 2099",
            kind=AnhurError.KIND_INVALID_REQUEST,
        )
    return acervo_as_of


__all__ = ["validate_acervo_as_of", "SEARCH_SCOPE_PUBLIC_LIBRARY", "SEARCH_SCOPE_LIBRARY_ALL", "validate_specializations"]
