"""One page read from the L4 acervo (ADR-0049).

Domain, in one sentence: the bytes of a page plus the content type the server sent.
Parity: Go ``AcervoPage``, TypeScript ``AcervoPage``.
"""

from pydantic import BaseModel, ConfigDict, Field


class AcervoPage(BaseModel):
    """``GET /api/v1/acervo/pages/{doc_key}/{page_number}``: the page bytes.

    ``content`` is a WebP image for the ``webp``/``thumb`` variants and UTF-8 text for
    ``text``; ``content_type`` is the server's ``Content-Type`` (``image/webp`` or
    ``text/plain; charset=utf-8``)."""

    model_config = ConfigDict(populate_by_name=True, extra="ignore")

    content: bytes = Field(default=b"")
    content_type: str = Field(default="")
