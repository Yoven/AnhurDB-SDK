"""ADR-0041: ``document`` is a served memory type (taxonomy grew from 13 to 14)."""

from anhurdb.models.enums import MemoryType


def test_document_is_a_memory_type() -> None:
    values = [member.value for member in MemoryType]
    assert "document" in values
    assert len(values) == 14
