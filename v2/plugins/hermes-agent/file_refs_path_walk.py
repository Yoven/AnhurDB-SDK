"""Inspect a STORED path one component at a time, never following a symlink below the root.

One domain: "does this stored path exist, is it gone, or can that not be said without
leaving the root". Port of ``plugins/core/file_refs_path_walk.go``.

Junior Tip [why not ``os.stat`` on the whole path — security review, 2026-12-03]: the
evaluation used to ``os.stat`` the stored path first and only later (just before
hashing) test that it does not leave the root through a symlink. ``os.stat`` FOLLOWS
symlinks. With a symlink already in the project — ``vendor -> ~/.ssh``, say — a stored
ref ``vendor/id_ed25519`` was stat'ed outside the root, and the two answers differed:
"removed" when the file did not exist, silence when it did. That difference is an
oracle for the existence of files outside the project. Lexical containment
(``validated_ref_path``) cannot see it, because ``vendor/id_ed25519`` IS lexically
inside.

Junior Tip [``lstat`` each component, top-down]: ``os.lstat`` does not follow the LAST
component, and every earlier component has already been proven to be a real directory,
so no call here can touch anything outside the root. The first symlink ends the walk as
"unverifiable" — the same answer whether its target exists or not, so nothing leaks.
The price: a file reached through a symlink INSIDE the repository (or a file that is
itself a symlink) is unverifiable too. Unverifiable is silent, never wrong, and
resolving the link to tell the two cases apart would mean touching its target, which
is exactly what this walk exists to avoid.
"""

from __future__ import annotations

import os
import stat
from typing import Optional, Tuple

# A component is a symlink, or could not be inspected.
STORED_PATH_UNVERIFIABLE = "unverifiable"
# A component does not exist, and nothing outside the root was touched to learn it.
STORED_PATH_MISSING = "missing"
# Every component exists and none is a symlink.
STORED_PATH_PRESENT = "present"


def inspect_stored_path(cleaned_root: str, absolute_path: str) -> Tuple[str, Optional[os.stat_result]]:
    """Walk from ``cleaned_root`` down to ``absolute_path``; return its state and, when present, its file info.

    Both arguments must already be validated: ``absolute_path`` is the cleaned join that
    ``validated_ref_path`` proved strictly inside ``cleaned_root``, and the root passed
    ``trusts_root``. Never raises.
    """
    root_prefix = cleaned_root if cleaned_root.endswith("/") else cleaned_root + "/"
    if not absolute_path.startswith(root_prefix) or absolute_path == root_prefix:
        return STORED_PATH_UNVERIFIABLE, None
    current_path = cleaned_root
    component_info: Optional[os.stat_result] = None
    for path_component in absolute_path[len(root_prefix):].split("/"):
        current_path = os.path.join(current_path, path_component)
        try:
            component_info = os.lstat(current_path)
        except FileNotFoundError:
            return STORED_PATH_MISSING, None
        except (OSError, ValueError):
            return STORED_PATH_UNVERIFIABLE, None  # ENOTDIR, EACCES…: cannot be said
        if stat.S_ISLNK(component_info.st_mode):
            return STORED_PATH_UNVERIFIABLE, None
    return STORED_PATH_PRESENT, component_info
