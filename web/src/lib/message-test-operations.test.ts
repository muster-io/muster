// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import type { MessageTestOperationInput, MessageTestSession } from "../api/gen/model";
import {
  checked,
  cleanupState,
  opened,
  published,
  replied,
  replySent,
  rootAddress,
  rootSent,
  testDraft,
  unknownRoot,
} from "../test/fixtures/message-tests";
import { nextIntent, operationInput, threadAvailable } from "./message-test-operations";

const editor = "one-editor";

test("only a confirmed root allows the previewed event with its own source, generation and revision", () => {
  expect(nextIntent(opened, testDraft, "reminder")).toBeUndefined();
  const input = operationInput(opened, editor, testDraft, "root", "create");
  expect(input).toMatchObject({
    slot: "root",
    root_generation: 0,
    slot_revision: 0,
    draft: testDraft,
  });
  expect(nextIntent(published, { ...testDraft, source: undefined }, "reminder")).toBeUndefined();
  expect(nextIntent(published, testDraft, "unclaimed")).toBeUndefined();
  expect(
    nextIntent(published, { ...testDraft, destination_etag: '"stale"' }, "root"),
  ).toBeUndefined();
  expect(nextIntent(published, testDraft, "reminder")).toBe("create");
  const editedRoot = {
    ...replied,
    root_revision: 4,
    last_operation: { ...rootSent, slot_revision: 4 },
  };
  expect(operationInput(editedRoot, editor, testDraft, "root", "update")).toMatchObject({
    root_generation: 1,
    slot_revision: 4,
  });
  expect(operationInput(editedRoot, editor, testDraft, "reminder", "update")).toMatchObject({
    root_generation: 1,
    slot_revision: 1,
    slot: "reminder",
  });
  const other = { ...testDraft, simulation: { event: "unclaimed" as const } };
  expect(operationInput(editedRoot, editor, other, "unclaimed", "create")).toMatchObject({
    root_generation: 1,
    slot_revision: 0,
    slot: "unclaimed",
  });
  const replacement = {
    ...replied,
    root_generation: 2,
    root_revision: 5,
    last_operation: { ...rootSent, root_generation: 2, slot_revision: 5 },
  };
  expect(operationInput(replacement, editor, testDraft, "reminder", "create")).toMatchObject({
    root_generation: 2,
    slot_revision: 0,
  });
});

test.each(["accepted", "started", "unknown"] as const)(
  "revision zero cannot authorize a create after %s",
  (state) => {
    const operation = {
      ...unknownRoot,
      state,
      replacement_available: false,
      duplicate_risk: false,
    };
    expect(nextIntent({ ...opened, last_operation: operation }, testDraft, "root")).toBeUndefined();
    const session = {
      ...published,
      reply_operations: [{ ...operation, slot: replySent.slot, root_generation: 1 }],
    };
    expect(nextIntent(session, testDraft, "reminder")).toBeUndefined();
  },
);

test("only the same MT, body, slot, generation and revision can authorize Send new", () => {
  const original = operationInput(opened, editor, testDraft, "root", "create");
  if (!original) throw new Error("Missing input");
  const previous = { input: original, id: unknownRoot.id };
  const session = { ...opened, last_operation: unknownRoot };
  const request = operationInput(session, editor, testDraft, "root", "replace", previous);
  expect(request).toMatchObject({
    replaces_operation_id: unknownRoot.id,
    intent: "replace",
    acknowledge_duplicate: true,
    slot: "root",
    slot_revision: 0,
    root_generation: 0,
    draft: testDraft,
  });
  expect(request?.operation_key).not.toBe(original.operation_key);
  expect(
    nextIntent(session, testDraft, "root", { ...previous, id: "MT000000000099" }),
  ).toBeUndefined();
  for (const change of [
    { slot: "reminder" },
    { root_generation: 1 },
    { slot_revision: 1 },
    { draft: { ...testDraft, language: "ru" } },
  ] satisfies Partial<MessageTestOperationInput>[]) {
    expect(
      nextIntent(session, testDraft, "root", { ...previous, input: { ...original, ...change } }),
    ).toBeUndefined();
  }
  const failed: MessageTestSession = {
    ...session,
    last_operation: {
      ...unknownRoot,
      intent: "replace",
      state: "failed",
      replacement_available: false,
    },
  };
  expect(nextIntent(failed, testDraft, "root", previous)).toBeUndefined();
  expect(
    nextIntent(
      {
        ...session,
        last_operation: {
          ...unknownRoot,
          state: "failed",
          replacement_available: false,
          duplicate_risk: false,
          reason: "refused",
        },
      },
      testDraft,
      "root",
    ),
  ).toBe("create");
});

test("missing Bridge edit support still allows a request for the authoritative refusal", () => {
  const bridge: MessageTestSession = {
    ...replied,
    target: {
      ...checked,
      channel: "bridge",
      capabilities: { ...checked.capabilities, edit_reply: false },
    },
  };
  expect(nextIntent(bridge, { ...testDraft, channel: "bridge" }, "reminder")).toBe("update");
});

test.each([
  "accepted",
  "started",
  "removed",
  "absent",
  "removed_or_absent",
  "unsupported",
  "inaccessible",
  "retryable",
  "unknown",
] as const)("cleanup state %s blocks reuse even when a send is in history", (state) => {
  const session = {
    ...replied,
    cleanup: cleanupState({ ...rootAddress, state }, { ...rootAddress, slot: replySent.slot }),
  };
  expect(nextIntent(session, testDraft, "root")).toBeUndefined();
  expect(nextIntent(session, testDraft, "reminder")).toBeUndefined();
  const replyGone = {
    ...session,
    cleanup: cleanupState(rootAddress, { ...rootAddress, slot: replySent.slot, state }),
  };
  expect(nextIntent(replyGone, testDraft, "root")).toBe("update");
  expect(nextIntent(replyGone, testDraft, "reminder")).toBeUndefined();
});

test("Telegram requires the current publication and its distinct verified discussion copy", () => {
  const session: MessageTestSession = {
    ...published,
    target: { ...checked, channel: "telegram" },
    cleanup: cleanupState(rootAddress),
  };
  const copy = { ...rootAddress, discussion_copy: true };
  expect(threadAvailable(session)).toBe(false);
  for (const change of [
    { current: false },
    { root_generation: 2 },
    { slot_revision: 2 },
    { state: "removed" as const },
  ]) {
    expect(
      threadAvailable({ ...session, cleanup: cleanupState(rootAddress, { ...copy, ...change }) }),
    ).toBe(false);
  }
  expect(threadAvailable({ ...session, cleanup: cleanupState(rootAddress, copy) })).toBe(true);
});
