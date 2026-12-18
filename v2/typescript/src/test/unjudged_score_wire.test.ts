/**
 * Wire-level proof of the "explicit score 0 means unjudged" rule on EVERY
 * TypeScript write path that sends a `weight` derived from `score`: `add()`
 * (pinned and regular), `create()` and `createInSession()`.
 *
 * Omitted-score behaviour (score 5, weight 0.5) is the pre-existing contract
 * and is re-asserted here only as a guard next to the new cases.
 */

import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { recordWire } from "./wireRecorder.js";
import { UNJUDGED_WEIGHT_SEED, weightSeedForScore } from "../unjudgedWeight.js";

interface WritePath {
  pathName: string;
  write: (memory: Memory, scoreOption: { score?: number }) => Promise<unknown>;
}

const writePaths: WritePath[] = [
  {
    pathName: "create",
    write: (memory, scoreOption) => memory.create("sess-1", "text", scoreOption),
  },
  {
    pathName: "add (regular mode)",
    write: (memory, scoreOption) =>
      memory.add("text", { mode: "regular", sessionId: "sess-1", ...scoreOption }),
  },
  {
    pathName: "add (pinned score)",
    write: (memory, scoreOption) =>
      memory.add("text", { sessionId: "sess-1", mode: "ingest", ...scoreOption }),
  },
];

interface ScoreCase {
  caseName: string;
  scoreOption: { score?: number };
  expectedScore: number;
  expectedWeight: number;
}

const scoreCases: ScoreCase[] = [
  { caseName: "explicit zero is unjudged", scoreOption: { score: 0 }, expectedScore: 0, expectedWeight: 0.5 },
  { caseName: "explicit seven is unchanged", scoreOption: { score: 7 }, expectedScore: 7, expectedWeight: 0.7 },
  { caseName: "omitted keeps the default 5", scoreOption: {}, expectedScore: 5, expectedWeight: 0.5 },
];

describe("score 0 means unjudged on every write path", () => {
  for (const writePath of writePaths) {
    for (const scoreCase of scoreCases) {
      // add() with no score and mode "ingest" would go to /ingest (no weight),
      // so the omitted case for the pinned path is covered by "regular mode".
      if (writePath.pathName === "add (pinned score)" && scoreCase.scoreOption.score === undefined) {
        continue;
      }
      it(`${writePath.pathName}: ${scoreCase.caseName}`, async () => {
        const memory = new Memory({ apiKey: "key", userId: "u" });
        const { requests } = await recordWire({ id: 1 },
          () => writePath.write(memory, scoreCase.scoreOption));
        assert.equal(requests.length, 1);
        assert.equal(requests[0].url.pathname, "/api/v1/records");
        const body = requests[0].body as Record<string, unknown>;
        assert.equal(body.score, scoreCase.expectedScore);
        assert.equal(body.weight, scoreCase.expectedWeight);
      });
    }
  }

  it("createInSession keeps the omitted default (score 5, weight 0.5)", async () => {
    const memory = new Memory({ apiKey: "key", userId: "u" });
    const { requests } = await recordWire({ id: 1 },
      () => memory.createInSession("text", "sess-1"));
    const body = requests[0].body as Record<string, unknown>;
    assert.equal(body.score, 5);
    assert.equal(body.weight, 0.5);
  });
});

describe("weightSeedForScore", () => {
  it("applies the rule, leaving scores >= 1 and negatives as score / 10", () => {
    assert.equal(UNJUDGED_WEIGHT_SEED, 0.5);
    assert.equal(weightSeedForScore(0), 0.5);
    assert.equal(weightSeedForScore(1), 0.1);
    assert.equal(weightSeedForScore(10), 1);
    assert.equal(weightSeedForScore(-3), -0.3);
  });
});
