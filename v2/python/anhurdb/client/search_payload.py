"""The ``POST /api/v1/search`` request body, built in ONE place.

One domain: turn the caller's search arguments into the JSON body, refusing
locally what can never succeed. Shared by ``search()`` and
``search_with_retrieval()`` (and every wrapper that delegates to them) so the two
request paths cannot silently diverge on which knobs get sent.

Junior Tip [why this left ``search.py``, 2026-12-13]: ``search.py`` was 351
lines, past the house ~300-line cut, and S7 F05 had to add three parameters to
it. The body builder is a pure function of its arguments — no connection, no
state — so it is the piece that splits cleanly and tests without a server.
"""

from typing import Any, Dict, Optional, Sequence

from .acervo_scopes import validate_acervo_as_of, validate_specializations
from .local_refusals import invalid_argument
from .session_filter import normalize_sessions


def build_search_payload(
    query: str,
    sessions: Sequence[str],
    *,
    limit: int,
    type_filter: Optional[str],
    scope: str,
    skip_query_embed: bool,
    skip_cognitive_rerank: bool,
    expand_related: bool,
    astar_weight: Optional[float],
    entity_jaccard_weight: Optional[float],
    mode: str,
    semantic_timeout_ms: int,
    debug_signals: bool,
    descend: bool = False,
    specializations: Optional[Sequence[str]] = None,
    acervo_as_of: Optional[str] = None,
    as_of: Optional[str] = None,
    since: Optional[str] = None,
    until: Optional[str] = None,
) -> Dict[str, Any]:
    """Build the ``POST /api/v1/search`` body shared by ``search()`` and
    ``search_with_retrieval()`` — one place so the two request paths
    cannot silently diverge on which knobs get sent.

    Every optional knob is OMITTED from the payload rather than sent at
    its "off" value, matching the server's own ``omitempty`` wire
    contract (``server/model/record.go`` ``SearchRequest``) and the
    ``skip_query_embed`` precedent (commit ``ff7f803``): a caller who
    never touched a knob gets the exact payload shape that existed
    before the knob was added, so the server's own default (not the
    SDK's) decides the behaviour."""
    if not query:
        # Go (ErrEmptyInput) and TypeScript refuse an empty query too; the
        # server would answer 400 "vector or text required" (S7 F03, 2026-12-13).
        raise invalid_argument("search", "query cannot be empty")
    resolved_sessions = normalize_sessions(sessions)
    payload: Dict[str, Any] = {
        "text": query,
        "limit": limit,
        "scope": scope,
        "sessions": resolved_sessions,
    }
    if type_filter:
        payload["type_filter"] = type_filter
    # Knobs de ablação (paridade REST/MCP/Go/TS, 2026-08-07): omitidos
    # quando False para preservar o wire default do servidor.
    if skip_query_embed:
        payload["skip_query_embed"] = True
    if skip_cognitive_rerank:
        payload["skip_cognitive_rerank"] = True
    # ADR-0021 (2026-08-10): expand_related is bool/opt-in, same
    # omit-when-false discipline as the ablation knobs above.
    if expand_related:
        payload["expand_related"] = True
    # astar_weight / entity_jaccard_weight: None means "caller never set
    # this", NOT "set it to 0.0". The server distinguishes the two with
    # a *float64 (nil vs 0.0) for exactly this reason — see
    # server/model/record.go SearchRequest.AstarWeight's Junior Tip. A
    # plain float default of 0.0 here would make "explicitly asked for
    # 0.0" and "never asked" indistinguishable on the wire, silently
    # forcing every unset caller into an explicit-zero override.
    if astar_weight is not None:
        payload["astar_weight"] = astar_weight
    if entity_jaccard_weight is not None:
        payload["entity_jaccard_weight"] = entity_jaccard_weight
    # ADR-0031 (2026-09-05): the three retrieval controls. Same
    # omit-when-unset discipline as every knob above — an empty ``mode``,
    # a zero budget and a false ``debug_signals`` are all left OFF the
    # wire so the server's own defaults (balanced / 700ms / no debug
    # block) apply, byte-for-byte as before the knobs existed.
    if mode:
        payload["mode"] = mode
    if semantic_timeout_ms > 0:
        payload["semantic_timeout_ms"] = semantic_timeout_ms
    if debug_signals:
        payload["debug_signals"] = True
    # ADR-0041: omit-unless-set, same discipline as the knobs above. A server that
    # predates ADR-0041 ignores the unknown key and answers flat.
    if descend:
        payload["descend"] = True
    # ADR-0048: omit-unless-set; refused locally outside the two acervo scopes.
    resolved_specializations = validate_specializations(scope, specializations)
    if resolved_specializations:
        payload["specializations"] = resolved_specializations
    # ADR-0049 §9: the L4-only reference DAY. A different wire key from the store-leg `as_of`.
    resolved_acervo_as_of = validate_acervo_as_of(scope, acervo_as_of)
    if resolved_acervo_as_of:
        payload["acervo_as_of"] = resolved_acervo_as_of
    payload.update(_temporal_window(as_of, since, until))
    return payload


def _temporal_window(
    as_of: Optional[str], since: Optional[str], until: Optional[str]
) -> Dict[str, str]:
    """Return the bi-temporal keys to put on the wire ({} = omit all).

    Junior Tip [why the SDK refuses the combination itself, 2026-12-13 — S7 F05]:
    the server's ``TemporalFilter.Validate`` answers 400 "as_of is mutually
    exclusive with since/until"; refusing here saves the round trip and makes the
    refusal the same 400 query error in Go, Python and TypeScript. Formats are
    NOT checked locally: the server owns the RFC3339 rule and names the field.
    Junior Tip [not ``acervo_as_of``]: that is a calendar DAY for the L4 leg;
    these are instants for the store legs. Different wire keys, sent together.
    """
    if as_of and (since or until):
        raise invalid_argument("search", "as_of is mutually exclusive with since/until")
    window: Dict[str, str] = {}
    if as_of:
        window["as_of"] = as_of
    if since:
        window["since"] = since
    if until:
        window["until"] = until
    return window


__all__ = ["build_search_payload"]
