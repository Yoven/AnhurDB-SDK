/**
 * Cross-SDK error-classification contract (S7, 2026-12-13).
 *
 * Loads the SHARED fixture `v2/scripts/parity/error_cases.json` — the same file
 * the Go and Python suites load — and feeds every case through the REAL
 * response→error path (`Memory.readContent` → `fetchOnce` →
 * `typedErrorForResponse`), with only `fetch` stubbed. Each case asserts
 * `kind`, `retryable`, `statusCode` and, when the case gives one, `code`.
 *
 * Junior Tip [why the fixture is not copied here]: a copy drifts. When one SDK
 * classifies a status differently from the other two, this file and its Go and
 * Python siblings fail on the same case name, which is the whole point of a
 * parity contract. A missing fixture FAILS the suite; it never skips, because
 * a contract test that silently ran zero cases proves nothing.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { Memory } from "../memory.js";
import { AnhurError } from "../errors.js";
import { withFetchResponder } from "./fetchResponder.js";

/** One case of the shared fixture, validated at load time (it is external JSON). */
interface ErrorCase {
  name: string;
  status: number;
  headers: Record<string, string>;
  body: unknown;
  expect: { kind: string; retryable: boolean; status: number; code?: string };
}

/** `<package root>/../scripts/parity/error_cases.json`, from `dist/test/test/`. */
const FIXTURE_PATH = resolve(__dirname, "..", "..", "..", "..", "scripts", "parity", "error_cases.json");

/** Parse and shape-check the fixture; any surprise is a loud failure. */
function loadCases(): ErrorCase[] {
  const parsed: unknown = JSON.parse(readFileSync(FIXTURE_PATH, "utf8"));
  const cases = (parsed as { cases?: unknown }).cases;
  assert.ok(Array.isArray(cases) && cases.length > 0, `no cases in ${FIXTURE_PATH}`);
  for (const errorCase of cases as ErrorCase[]) {
    assert.equal(typeof errorCase.name, "string");
    assert.equal(typeof errorCase.status, "number");
    assert.equal(typeof errorCase.expect?.kind, "string", `${errorCase.name}: expect.kind`);
    assert.equal(typeof errorCase.expect?.retryable, "boolean", `${errorCase.name}: expect.retryable`);
  }
  return cases as ErrorCase[];
}

const CASES = loadCases();

describe("shared error contract (v2/scripts/parity/error_cases.json)", () => {
  it("loaded the shared fixture", () => {
    assert.ok(CASES.length >= 8, `expected the 8 shared cases, got ${CASES.length}`);
  });

  for (const errorCase of CASES) {
    it(errorCase.name, async () => {
      const memory = new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" });
      const { thrown } = await withFetchResponder(
        () => new Response(JSON.stringify(errorCase.body), {
          status: errorCase.status,
          headers: { "Content-Type": "application/json", ...errorCase.headers },
        }),
        () => memory.readContent(1),
      );
      assert.ok(thrown instanceof AnhurError, `${errorCase.name}: expected AnhurError, got ${String(thrown)}`);
      assert.equal(thrown.kind, errorCase.expect.kind, `${errorCase.name}: kind`);
      assert.equal(thrown.retryable, errorCase.expect.retryable, `${errorCase.name}: retryable`);
      assert.equal(thrown.statusCode, errorCase.expect.status, `${errorCase.name}: status`);
      if (errorCase.expect.code !== undefined) {
        assert.equal((thrown as { code?: unknown }).code, errorCase.expect.code, `${errorCase.name}: code`);
      }
    });
  }
});
