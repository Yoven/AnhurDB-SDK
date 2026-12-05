"""The acervo scope names and the local ``specializations`` check (ADR-0048).

One domain in one sentence: the two read-only scope values and the rule that
``specializations`` is valid only with them. A leaf module (imports only the error type) so
both ``search.py`` and ``acervo.py`` can use it without a circular import. Parity: Go
``client/acervo.go`` validateSpecializationsForScope, TypeScript ``src/acervo.ts``.
"""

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

__all__ = ["SEARCH_SCOPE_PUBLIC_LIBRARY", "SEARCH_SCOPE_LIBRARY_ALL", "validate_specializations"]
