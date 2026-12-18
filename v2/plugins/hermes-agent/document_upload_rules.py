"""The SELECTION rules of the document attachments.

One domain: "given a file_ref the session just fingerprinted, may its bytes leave
this machine as an attachment, and if not, which rule said no". Port of
``plugins/core/document_upload_rules.go``: same allowlist, same secret fragments,
same evaluation order, same reason strings (they are part of the log contract).
The orchestration (budget, cap, the upload call, the logs) is ``document_upload``.
"""

from __future__ import annotations

import hashlib
import os
import stat
from typing import Dict, Optional, Sequence, Tuple

from .file_refs import FileRef
from .file_refs_trust import FileRefCheckRun, resolves_inside_root, validated_ref_path
from .file_refs_paths import clean_path

# Largest document uploaded as an attachment (128 KiB).
#
# Junior Tip [calibration measured by the Go plugin, 2026-12-03]: 332 .md files of
# one documentation-heavy workspace: p50 8 KiB, p95 43 KiB, p99 71 KiB, max 92 KiB.
# 128 KiB sits above that max, so honest notes and specs fit, while a pasted log named *.txt
# (megabytes) does not. It also bounds what one turn may read into memory and push
# over the network: 5 uploads x 128 KiB = 640 KiB worst case.
MAX_DOCUMENT_UPLOAD_BYTES = 128 << 10

# The skip reasons, in the exact order the rules are evaluated. The string is what
# the summary log line prints.
SKIP_NOT_DOCUMENT = "not_document"
SKIP_HIDDEN_PATH = "hidden_path"
SKIP_SECRET_NAME = "secret_name"
SKIP_UNTRUSTED_ROOT = "untrusted_root"
SKIP_OUTSIDE_ROOT = "outside_root"
SKIP_OVER_DELTA_CAP = "over_delta_cap"
SKIP_UNREADABLE_OR_TOO_BIG = "unreadable_or_too_big"
SKIP_CHANGED_SINCE_FINGERPRINT = "changed_since_fingerprint"

DOCUMENT_SKIP_REASONS_IN_ORDER: Tuple[str, ...] = (
    SKIP_NOT_DOCUMENT,
    SKIP_HIDDEN_PATH,
    SKIP_SECRET_NAME,
    SKIP_UNTRUSTED_ROOT,
    SKIP_OUTSIDE_ROOT,
    SKIP_OVER_DELTA_CAP,
    SKIP_UNREADABLE_OR_TOO_BIG,
    SKIP_CHANGED_SINCE_FINGERPRINT,
)

# Allowlist: prose a person wrote, not code. Code already lives in the repository
# and the file_refs hash is enough to flag it; a document is what is worth searching.
DOCUMENT_EXTENSIONS = frozenset({".md", ".markdown", ".txt", ".rst", ".adoc", ".pdf", ".docx"})

# Lowercase substrings that make a base name look like it holds a secret.
# Deliberately broad: "tokenizer.md" is refused too, the cheap side to err on — a
# missed upload costs a search hit, a leaked credential costs far more.
SECRET_NAME_FRAGMENTS: Tuple[str, ...] = (
    "secret", "credential", "password", "passwd", "token",
    "apikey", "api_key", "api-key", "private", "id_rsa",
)


def go_extension(slash_path: str) -> str:
    """Go ``filepath.Ext``: from the last ``.`` of the final element, dot included.

    Junior Tip [not ``os.path.splitext``]: ``splitext(".md")`` answers ``""`` (a
    leading dot is not an extension) while Go answers ``".md"``. The two plugins
    would then report a different skip reason for the same ref.
    """
    for character_index in range(len(slash_path) - 1, -1, -1):
        if slash_path[character_index] == "/":
            break
        if slash_path[character_index] == ".":
            return slash_path[character_index:]
    return ""


def go_base_name(slash_path: str) -> str:
    """Go ``filepath.Base``: last element, trailing slashes dropped, ``.`` when empty."""
    if not slash_path:
        return "."
    stripped_path = slash_path.rstrip("/")
    if not stripped_path:
        return "/"
    return stripped_path.rsplit("/", 1)[-1]


def document_skip_reason_before_disk(ref: FileRef) -> str:
    """Apply the three rules that need only the path TEXT; ``""`` when none refuses.

    Rules: not_document, hidden_path, secret_name.

    Junior Tip [why these three run first, and never touch the disk]: a stat on a
    path is itself an access. Most refs of a normal turn are code, and a hidden or
    secret-looking path is exactly the kind we must not even stat or open. Keeping
    the text-only rules in their own function makes "returns before the disk" true
    by construction (the tests prove it with paths that do not exist).
    """
    if go_extension(ref.path).lower() not in DOCUMENT_EXTENSIONS:
        return SKIP_NOT_DOCUMENT
    for path_component in ref.path.split("/"):
        if path_component.startswith("."):
            return SKIP_HIDDEN_PATH
    lower_base_name = go_base_name(ref.path).lower()
    for secret_fragment in SECRET_NAME_FRAGMENTS:
        if secret_fragment in lower_base_name:
            return SKIP_SECRET_NAME
    return ""


def document_skip_reason_for_location(
    check_run: FileRefCheckRun, ref: FileRef
) -> Tuple[Optional[str], str]:
    """Apply untrusted_root and outside_root; return ``(absolute_path, "")`` or ``(None, reason)``.

    Junior Tip [same trust rule as the read side]: ``trusts_root`` decides which
    directories this code may look at when memories come BACK; reusing it for what
    goes OUT means ONE definition of "the session's project", not two that drift. An
    empty or unusable working directory trusts nothing, so nothing is uploaded —
    silent, never wrong. ``validated_ref_path`` is the same containment check the
    read side runs; a ref it rejects cannot be proven inside its root, so it is
    reported as outside_root.
    """
    if not check_run.trusts_root(clean_path(ref.root)):
        return None, SKIP_UNTRUSTED_ROOT
    joined_path = validated_ref_path(ref)
    if joined_path is None or not resolves_inside_root(ref.root, joined_path):
        return None, SKIP_OUTSIDE_ROOT
    return joined_path, ""


def read_document_for_upload(
    absolute_path: str, expected_sha256: str, max_bytes: int
) -> Tuple[Optional[bytes], str]:
    """Read the bytes to upload and prove they are the bytes whose hash is stored.

    Returns ``(content, "")`` or ``(None, reason)`` with reason unreadable_or_too_big
    or changed_since_fingerprint.

    Junior Tip [the bytes uploaded must be the bytes hashed]: the fingerprint was
    taken before the network round trips of the delivery, and the user may have kept
    editing since. Uploading "whatever is on disk now" next to a stored hash of an
    older version would make the later "this file changed" flag lie: the attachment
    would already contain the change. So the bytes read here are hashed again and
    compared with the stored hash; on a mismatch the document is skipped and the ref
    stays honest. Hashing the bytes we hold (not re-reading the file) leaves no
    window between "checked" and "sent".

    Junior Tip [stat BEFORE open, then verify the handle]: a FIFO blocks open
    forever, ``/dev/zero`` never ends, a file can be swapped or grow between calls.
    Stat refuses non-regular files before any open, the ``fstat`` closes the swap
    window, and reading ``max + 1`` bytes is how "grew" is detected.
    """
    try:
        path_info = os.stat(absolute_path)
        if not stat.S_ISREG(path_info.st_mode) or path_info.st_size > max_bytes:
            return None, SKIP_UNREADABLE_OR_TOO_BIG
        with open(absolute_path, "rb") as opened_file:
            handle_info = os.fstat(opened_file.fileno())
            if not stat.S_ISREG(handle_info.st_mode) or handle_info.st_size > max_bytes:
                return None, SKIP_UNREADABLE_OR_TOO_BIG
            content_bytes = opened_file.read(max_bytes + 1)
    except (OSError, ValueError):
        return None, SKIP_UNREADABLE_OR_TOO_BIG
    if len(content_bytes) > max_bytes:
        return None, SKIP_UNREADABLE_OR_TOO_BIG
    if hashlib.sha256(content_bytes).hexdigest() != expected_sha256.lower():
        return None, SKIP_CHANGED_SINCE_FINGERPRINT
    return content_bytes, ""


def format_document_skip_summary(skip_counts: Dict[str, int]) -> Tuple[str, int]:
    """Per-reason counters in evaluation order, plus the total.

    Example: ``"not_document=1 hidden_path=0 ..."``.
    """
    summary_parts: Sequence[str] = [
        f"{reason}={skip_counts.get(reason, 0)}" for reason in DOCUMENT_SKIP_REASONS_IN_ORDER
    ]
    total_skipped = sum(skip_counts.get(reason, 0) for reason in DOCUMENT_SKIP_REASONS_IN_ORDER)
    return " ".join(summary_parts), total_skipped
