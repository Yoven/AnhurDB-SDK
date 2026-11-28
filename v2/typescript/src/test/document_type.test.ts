/**
 * ADR-0041: `document` is a served memory type (taxonomy grew from 13 to 14).
 * Mirrors Go `client/list_types_document_test.go` and Python `tests/test_document_type.py`.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import type { MemoryType } from "../coreTypes.js";

describe("document memory type", () => {
  it("is part of the compile-time MemoryType union", () => {
    const documentType: MemoryType = "document";
    assert.equal(documentType, "document");
  });

  it("is served by listTypes() without a network call", () => {
    const listed = new Memory({ apiKey: "key", userId: "u" }).listTypes();
    assert.ok(listed.includes("document"));
    assert.equal(listed.length, 14);
  });
});
