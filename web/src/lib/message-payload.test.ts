// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import { bridgeView } from "./message-payload";

const first = { id: "a", kind: "labels", format: "plain", fallback: "One" };
const last = { ...first, id: "b", fallback: "Two" };
const layout = { show_number: false, show_status_word: false, blocks: [first, last] };

function inspect(value: unknown, reply = false) {
  return bridgeView({ assumed_limits: false, payload: { body: "Complete", layout: value } }, reply);
}

test("Bridge root and Thread layouts have separate required fields", () => {
  expect(inspect(layout).blocks).toEqual([first, last]);
  expect(inspect({ blocks: layout.blocks }, true).blocks).toEqual([first, last]);
  expect(inspect({ blocks: layout.blocks }).blocks).toBeUndefined();
  expect(inspect(layout, true).blocks).toBeUndefined();
});

test.each([
  { reason: "empty list", blocks: [] },
  { reason: "duplicate ID", blocks: [first, first] },
  { reason: "blank fallback", blocks: [first, { ...last, fallback: "  " }] },
  { reason: "invalid field", blocks: [first, { ...last, fields: [{ name: "Pod" }] }] },
  { reason: "missing resolved emoji", blocks: [first, { ...last, rows: [{ resolved: true }] }] },
  {
    reason: "invalid nested link",
    blocks: [
      first,
      {
        ...last,
        rows: [
          { resolved: false, labels: [{ name: "pod", values: [{ value: "", links: [{}] }] }] },
        ],
      },
    ],
  },
])("an unusable Bridge layout falls back as a whole for $reason", ({ blocks }) => {
  expect(inspect({ ...layout, blocks })).toMatchObject({
    body: "Complete",
    blocks: undefined,
    reason: "invalid",
  });
});
