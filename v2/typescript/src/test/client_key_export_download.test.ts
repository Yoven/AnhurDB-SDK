/**
 * `downloadExport`: streaming, Range resume and refusals against the fake.
 * Same cases as Go `client_key_export_download_test.go` and Python
 * `tests/test_client_export_download.py`.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { mkdtemp, readFile, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { ClientAPI } from "../clientKeyApi.js";
import { AnhurClientAPIError } from "../clientKeyErrors.js";
import { AnhurConnectionError, AnhurQueryError } from "../errors.js";
import { withExportFake, type FakeExportServer } from "./exportFake.js";

const PACKAGE_BYTES = randomBytes(3 << 20); // 3 MiB, incompressible

function apiFor(fake: FakeExportServer): ClientAPI {
  return new ClientAPI({ clientKey: "client_key_secret", url: fake.baseUrl });
}

async function exists(path: string): Promise<boolean> {
  return stat(path).then(() => true, () => false);
}

/** Run `body` with a fake serving PACKAGE_BYTES and a fresh destination path. */
async function withDownload(body: (fake: FakeExportServer, destination: string) => Promise<void>): Promise<void> {
  const directory = await mkdtemp(join(tmpdir(), "anhur-export-"));
  await withExportFake(async (fake) => {
    fake.downloadBytes = PACKAGE_BYTES;
    await body(fake, join(directory, "out.anhur"));
  });
}

describe("downloadExport", () => {
  it("streams to disk without a partial leftover", () =>
    withDownload(async (fake, destination) => {
      const download = await apiFor(fake).downloadExport("job-1", destination);
      assert.ok((await readFile(destination)).equals(PACKAGE_BYTES));
      assert.deepEqual(download, { path: destination, bytes: PACKAGE_BYTES.length, resumedFrom: 0 });
      assert.equal(await exists(destination + ".partial"), false);
      const sent = fake.requests[0];
      assert.deepEqual([sent.method, sent.path, sent.apiKey, sent.range],
        ["GET", "/api/v1/client/export/job-1/download", "client_key_secret", undefined]);
    }));

  it("resumes from a partial file with Range", () =>
    withDownload(async (fake, destination) => {
      const onDisk = (1 << 20) + 17;
      await writeFile(destination + ".partial", PACKAGE_BYTES.subarray(0, onDisk));
      const download = await apiFor(fake).downloadExport("job-1", destination);
      assert.equal(fake.requests[0].range, `bytes=${onDisk}-`);
      assert.ok((await readFile(destination)).equals(PACKAGE_BYTES));
      assert.equal(download.resumedFrom, onDisk);
    }));

  it("interrupted, then resumed", () =>
    withDownload(async (fake, destination) => {
      fake.downloadMode = "abort-after:1000000";
      const api = apiFor(fake);
      await assert.rejects(api.downloadExport("job-1", destination), AnhurConnectionError);
      const partialSize = (await stat(destination + ".partial")).size;
      assert.ok(partialSize > 0 && partialSize < PACKAGE_BYTES.length, `partial size ${partialSize}`);
      assert.equal(await exists(destination), false);
      await api.downloadExport("job-1", destination);
      assert.ok((await readFile(destination)).equals(PACKAGE_BYTES));
      assert.equal(fake.requests[1].range, `bytes=${partialSize}-`);
    }));

  it("a server that ignores Range restarts from zero", () =>
    withDownload(async (fake, destination) => {
      fake.downloadMode = "ignore-range";
      await writeFile(destination + ".partial", "stale-garbage");
      const download = await apiFor(fake).downloadExport("job-1", destination);
      assert.equal(download.resumedFrom, 0);
      assert.ok((await readFile(destination)).equals(PACKAGE_BYTES));
    }));

  it("416: a complete partial is promoted, a stale one is refetched", () =>
    withDownload(async (fake, destination) => {
      const stale = destination + ".stale";
      await writeFile(destination + ".partial", PACKAGE_BYTES);
      await writeFile(stale + ".partial", Buffer.concat([PACKAGE_BYTES, Buffer.from([1, 2, 3])]));
      const api = apiFor(fake);
      await api.downloadExport("job-1", destination);
      await api.downloadExport("job-1", stale);
      assert.ok((await readFile(destination)).equals(PACKAGE_BYTES));
      assert.ok((await readFile(stale)).equals(PACKAGE_BYTES));
    }));

  it("a refusal creates no file; bad input is refused locally", () =>
    withDownload(async (fake, destination) => {
      fake.downloadRefusal = "job is running";
      const api = apiFor(fake);
      await assert.rejects(api.downloadExport("job-1", destination), (error: unknown) => {
        assert.ok(error instanceof AnhurClientAPIError);
        assert.deepEqual([error.statusCode, error.code], [409, "export_not_ready"]);
        return true;
      });
      assert.equal(await exists(destination), false);
      assert.equal(await exists(destination + ".partial"), false);
      await assert.rejects(api.downloadExport("job-1", ""), AnhurQueryError);
    }));
});
