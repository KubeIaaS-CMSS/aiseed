import assert from "node:assert/strict";
import { test } from "node:test";
import { customArgsFromRows, rowsFromCustomArgs, validateCustomArgRow } from "../src/pages/deploy/customArgs.ts";

test("custom arguments group flags and their raw values", () => {
  const rows = rowsFromCustomArgs(
    `--enable-expert-parallel --tensor-parallel-size 3 --additional-config '{"combine_quant_mode":4}'`,
  );

  assert.deepEqual(rows, [
    { flag: "--enable-expert-parallel", value: "" },
    { flag: "--tensor-parallel-size", value: "3" },
    { flag: "--additional-config", value: `'{"combine_quant_mode":4}'` },
  ]);
  assert.equal(
    customArgsFromRows(rows),
    `--enable-expert-parallel
--tensor-parallel-size 3
--additional-config '{"combine_quant_mode":4}'`,
  );
});

test("custom arguments preserve quoted multi-line values", () => {
  const input = `--additional-config '{
  "multistream_overlap_shared_expert": true,
  "combine_quant_mode": 4
}'`;
  const rows = rowsFromCustomArgs(input);

  assert.equal(rows.length, 1);
  assert.equal(rows[0].flag, "--additional-config");
  assert.equal(rows[0].value, `'{
  "multistream_overlap_shared_expert": true,
  "combine_quant_mode": 4
}'`);
  assert.equal(customArgsFromRows(rows), input);
});

test("custom arguments preserve the original quote style when editing", () => {
  const input = '--served-model-name "dsv41" --display-name "two words"';
  const rows = rowsFromCustomArgs(input);

  assert.deepEqual(rows, [
    { flag: "--served-model-name", value: '"dsv41"' },
    { flag: "--display-name", value: '"two words"' },
  ]);
  assert.equal(
    customArgsFromRows(rows),
    `--served-model-name "dsv41"
--display-name "two words"`,
  );
});

test("an explicit empty shell value remains different from a flag without a value", () => {
  const rows = [
    { flag: "--enable-expert-parallel", value: "" },
    { flag: "--served-model-name", value: "''" },
  ];

  assert.equal(customArgsFromRows(rows), "--enable-expert-parallel\n--served-model-name ''");
});

test("custom argument rows reject ambiguous shell boundaries", () => {
  assert.equal(validateCustomArgRow({ flag: "tensor-parallel-size", value: "3" }), "invalid_flag");
  assert.equal(validateCustomArgRow({ flag: "--tensor-parallel-size 3", value: "" }), "invalid_flag");
  assert.equal(validateCustomArgRow({ flag: "--tensor-parallel-size", value: "3 4" }), "unquoted_value");
  assert.equal(validateCustomArgRow({ flag: "--additional-config", value: `'{"combine_quant_mode": 4}'` }), undefined);
  assert.equal(validateCustomArgRow({ flag: "--additional-config", value: `'{"combine_quant_mode": 4}` }), "invalid_value");
  assert.equal(validateCustomArgRow({ flag: "", value: "" }), undefined);
});
