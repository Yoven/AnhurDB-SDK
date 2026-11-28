from enum import Enum

class MemoryType(str, Enum):
    """
    Cognitive memory types defined by the AnhurDB epistemology.
    """
    # Canonical AnhurDB taxonomy (13 types).
    #
    # Junior Tip [taxonomy SSOT]: the authority is AnhurCore's core.yaml, mirrored
    # by the server's schema.MemoryTypes — not this file. (Corrected 2026-09-05:
    # this used to cite an "MCP list_types tool"; that tool was retired in the
    # 47→22 cut of ADR-0013 Fase 4 and is now `list_sessions(include=["totals"])`
    # — see AnhurDB/docs/MCP_TOOLS.md.) Memory.list_types() derives straight from
    # this enum, so a missing
    # member silently shortens the public taxonomy. Keep Go, Python, TypeScript
    # and core.yaml in step, in the same change.
    EPISODIC = "episodic"
    FACT = "fact"
    PREFERENCE = "preference"
    DECISION = "decision"
    TASK = "task"
    RISK = "risk"
    REASONING = "reasoning"
    IDEA = "idea"
    EMOTION = "emotion"
    CONSOLIDATED = "consolidated"
    HUB = "hub"
    FILE = "file"
    ROUTER = "router"  # Macro-theme backbone: a hub of hubs (ADR-0005)
    DOCUMENT = "document"  # Per-file index node built over a library document (ADR-0041)

class MemoryStatus(str, Enum):
    """
    Processing status of a memory record.

    Junior Tip [no ``PENDING`` — removed in 4.0.0]: the server never writes
    record status ``"pending"``; ``pending`` is an ``extraction_status`` value
    of the ingest pipeline (``server/service/ingest.go:233``), a different
    field. A member nobody can ever receive invites filters that match nothing.
    The read model ``Record.status`` is a plain ``str``, so an unexpected value
    still parses verbatim.
    """
    SAVED = "saved"                                # Written, awaiting processing
    PROCESSING = "processing"                      # Being processed
    COMPLETED = "completed"                        # Processing complete
    FAILED = "failed"                              # Processing failed
    ARCHIVED = "archived"                          # Soft-deleted
    DECAYED = "decayed"                            # Low-fidelity (memory decay applied)
    CONSOLIDATED = "consolidated"                  # Included in a summary record
    LINKED = "linked"                              # Cross-session links established
    HUBBED = "hubbed"                              # Grouped into a topic cluster
    PENDING_JUDGE = "pending_judge"                # Pending review
    FAILED_JUDGE = "failed_judge"                  # Review rejected
    FAILED_CONSOLIDATION = "failed_consolidation"  # Summarization failed
