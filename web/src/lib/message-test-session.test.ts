// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { afterEach, expect, test, vi } from "vitest";

import { opened, tester } from "../test/fixtures/message-tests";
import { acquireTab, editorReload, testKey } from "./message-test-session";

const scope = "test-" + testKey();
const storage = "muster.editor.test." + scope;
const actor = tester.user.id;
const leases: AbortController[] = [];

async function tab(reload = false, user = actor) {
  const lease = new AbortController();
  leases.push(lease);
  const result = await acquireTab(scope, user, lease.signal, reload);
  if (!result) throw new Error("Missing editor tab");
  const held = async () => {
    const snapshot = await navigator.locks.query();
    return snapshot.held?.some((lock) => lock.name === "muster-editor-" + result.editor);
  };
  return {
    ...result,
    held,
    release: async () => {
      lease.abort();
      // abort() resolves the lock callback's promise. The browser releases
      // the lock asynchronously, after the callback has returned.
      await expect.poll(held).toBe(false);
    },
  };
}

afterEach(() => {
  vi.restoreAllMocks();
  for (const lease of leases.splice(0)) lease.abort();
  sessionStorage.removeItem(storage);
});

test("only one of two simultaneous tabs can claim a copied reference", async () => {
  const original = await tab();
  original.remember(opened.id);
  original.leave();
  await expect(original.held()).resolves.toBe(true);
  await original.release();
  const pair = await Promise.all([tab(true), tab(true)]);
  expect(pair.filter((t) => t.session === opened.id)).toHaveLength(1);
  expect(pair[0].editor).not.toBe(pair[1].editor);
});

test("reloading the catalogue never counts as a direct reload of its editor", () => {
  const catalogue = new URL("/message-profiles", location.href).href;
  const editor = catalogue + "/MP000000000001";
  expect(editorReload({ name: catalogue, type: "reload" }, editor)).toBe(false);
  expect(editorReload({ name: editor, type: "back_forward" }, editor)).toBe(false);
  expect(editorReload({ name: editor, type: "reload" }, editor)).toBe(true);
});

test("reloading Layout and following the Route profile link needs a restoration choice", () => {
  const layout = new URL("/routes/RT000000000001/message-layout", location.href).href;
  const editor = layout + "?profile=true";
  expect(editorReload({ name: layout, type: "reload" }, editor)).toBe(false);
  expect(editorReload({ name: layout + "?profile=false", type: "reload" }, editor)).toBe(false);
  expect(editorReload({ name: editor, type: "reload" }, editor)).toBe(true);
});

test("only a verified lock owner persists bounded recovery metadata for the same session", async () => {
  const original = await tab();
  const allowed = { operation_key: testKey(), phase: "check" as const, cleanup_revision: "first" };
  const details = { ...allowed, draft: { source: "private-example" }, confirmation: "proof" };
  const recovery = { messages: [], cleanup: details };
  original.record(opened.id, recovery);
  expect(sessionStorage.getItem(storage)).toBeNull();
  original.remember(opened.id);
  original.record("MS000000000099", recovery);
  expect(JSON.parse(sessionStorage.getItem(storage) ?? "null")).not.toHaveProperty("recovery");
  original.record(opened.id, recovery);
  original.remember(opened.id);
  original.leave();
  await original.release();
  original.record(opened.id, { messages: [] });
  const restored = await tab(true);
  expect(restored.recovery).toEqual({ messages: [], cleanup: allowed });
  expect(sessionStorage.getItem(storage)).not.toContain("private-example");
  expect(sessionStorage.getItem(storage)).not.toContain("proof");
  restored.forget();
  expect(sessionStorage.getItem(storage)).toBeNull();
});

test("a live editor excludes a duplicate even when the copy claims reload", async () => {
  const first = await tab();
  first.remember(opened.id);
  const duplicate = await tab(true);
  expect(duplicate.editor).not.toBe(first.editor);
  expect(duplicate.session).toBeUndefined();
  await expect(first.held()).resolves.toBe(true);
  await first.release();
  expect(duplicate.session).toBeUndefined();
});

test("only a verified editor can pass a reload handoff, and it works exactly once", async () => {
  const first = await tab();
  first.remember(opened.id);
  expect(JSON.parse(sessionStorage.getItem(storage) ?? "null")).toEqual({
    actor,
    editor: first.editor,
    session: opened.id,
  });
  first.leave();
  await first.release();
  const reload = await tab(true);
  expect(reload).toMatchObject({ editor: first.editor, session: opened.id, prompt: false });
  reload.remember(opened.id);
  reload.leave();
  await reload.release();
  const restored = await tab();
  expect(restored).toMatchObject({ session: opened.id, prompt: true });
  restored.leave();
  await restored.release();
  const uncertain = await tab(true);
  expect(uncertain).toMatchObject({ session: opened.id, prompt: true });
  uncertain.forget();
  await uncertain.release();
  expect((await tab()).session).toBeUndefined();
});

test("another User, unavailable storage or a malformed reference starts separately", async () => {
  const first = await tab();
  first.remember(opened.id);
  await first.release();
  expect((await tab(false, "SR000000000021")).session).toBeUndefined();
  expect(sessionStorage.getItem(storage)).toBeNull();
  sessionStorage.setItem(storage, "{");
  expect((await tab()).session).toBeUndefined();
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
    throw new Error("blocked");
  });
  expect((await tab()).session).toBeUndefined();
});

test("a refused Web Lock cannot grant control or persist a new session", async () => {
  const original = await tab();
  original.remember(opened.id);
  original.leave();
  await original.release();
  vi.spyOn(navigator.locks, "request").mockRejectedValue(
    new DOMException("blocked", "SecurityError"),
  );
  const next = await tab(true);
  expect(next.editor).not.toBe(original.editor);
  expect(next.session).toBeUndefined();
  next.remember("MS000000000002");
  expect(sessionStorage.getItem(storage)).toBeNull();
});

test("the cleanup of a previous mount cannot change the next tab's reference", async () => {
  const old = await tab();
  await old.release();
  const next = await tab();
  next.remember(opened.id);
  old.forget();
  old.remember("MS000000000002");
  old.leave();
  expect(JSON.parse(sessionStorage.getItem(storage) ?? "null")).toEqual({
    actor,
    editor: next.editor,
    session: opened.id,
  });
});
