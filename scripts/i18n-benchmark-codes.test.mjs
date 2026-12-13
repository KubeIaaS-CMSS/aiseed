import assert from "node:assert/strict";
import test from "node:test";
import { benchmarkErrorDeclarations } from "./i18n-benchmark-codes.mjs";

test("existing literal and centrally owned benchmark codes retain both directions of coverage", () => {
  const result = benchmarkErrorDeclarations(`const BenchmarkErrorOld = "BENCHMARK_OLD"
const BenchmarkErrorQueued = messages.ErrorBenchmarkQueued`, [
    `const ErrorBenchmarkQueued = "BENCHMARK_QUEUED"
const ErrorOther = "OTHER_ERROR"`,
  ]);
  assert.deepEqual([...result.codes], ["BENCHMARK_OLD", "BENCHMARK_QUEUED"]);
  assert.deepEqual(result.errors, []);
  assert.equal(result.codes.has("OTHER_ERROR"), false);
});

test("an unresolved alias fails instead of silently dropping the required translation", () => {
  const result = benchmarkErrorDeclarations(`const BenchmarkErrorQueued = messages.ErrorMissing`, []);
  assert.deepEqual(result.errors, ["BenchmarkErrorQueued: unresolved messages code ErrorMissing"]);
  assert.equal(result.codes.size, 0);
});
