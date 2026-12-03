"""How a stale memory is shown to the model: the warning text and its header note.

One domain: the PRESENTATION of the staleness result. The text is byte-identical to
``renderStaleWarning`` / ``staleNoteSentence`` / ``neutralizeBlockMarkup`` in
``plugins/core/turn_recall_render.go``, so a person (or a test) reading either
plugin's block recognises the same sentence. The decision that a file is stale
lives in ``file_refs_evaluate``.
"""

from __future__ import annotations

from typing import Sequence

from .file_refs_evaluate import STALE_REASON_REMOVED, StaleFile

# How many paths one warning names before "(+N more)".
MAX_STALE_FILES_SHOWN = 3

# Explains the warning marker. States a fact and gives no order to the model.
# Junior Tip [factual phrasing, not commands]: text framed as out-of-band system
# instructions can trip the model's prompt-injection defences, which then surfaces
# it to the user instead of using it. The sentence says what the marker means.
STALE_NOTE_SENTENCE = (
    "A ⚠ note names files that were edited in the conversation a memory came from "
    "and that differ on disk now; that memory may describe older code."
)


def neutralize_block_markup(raw_text: str) -> str:
    """Swap ``<`` and ``>`` for the look-alike ``‹`` and ``›``.

    Junior Tip [why stored text cannot carry angle brackets]: a display path comes
    from metadata a tenant writer controlled and lands in the model's context. A
    path containing ``</anhur-recall>`` would close our block early and whatever
    followed would read as outside the memory data — a prompt-injection path into
    every future turn. The look-alikes keep it readable but unforgeable.
    """
    return raw_text.replace("<", "‹").replace(">", "›")


def render_stale_warning(stale_files: Sequence[StaleFile]) -> str:
    """`` ⚠ edited when this was written, differs on disk now: a/b.go, c.go (removed) (+2 more)``.

    Returns ``""`` when nothing is stale, so a block with no stale hit is
    byte-identical to the block without this feature.
    """
    if not stale_files:
        return ""
    shown_count = min(len(stale_files), MAX_STALE_FILES_SHOWN)
    shown_paths = []
    for stale_file in stale_files[:shown_count]:
        shown_path = neutralize_block_markup(stale_file.display_path)
        if stale_file.reason == STALE_REASON_REMOVED:
            shown_path += " (removed)"
        shown_paths.append(shown_path)
    warning = " ⚠ edited when this was written, differs on disk now: " + ", ".join(shown_paths)
    hidden_count = len(stale_files) - shown_count
    if hidden_count > 0:
        warning += f" (+{hidden_count} more)"
    return warning
