// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type {
  MessageProfileDraft,
  MessageTestOperation,
  MessageTestSession,
} from "../api/gen/model";
import i18n from "../i18n";
import { testKey } from "../lib/message-test-session";
import { operations, opsTarget } from "../test/fixtures/message-profiles";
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
  tester,
  unknownRoot,
} from "../test/fixtures/message-tests";
import { PETR, SERGEY, problem, reply, seedSession } from "../test/fixtures/schedules";
import { MessageTestPanel } from "./message-test-panel";

const sessions = "/api/v1/message-test-sessions";
const read = sessions + "/" + opened.id;
const targetPath = "/api/v1/message-test-targets/preview";
const storage = "muster.editor.test." + operations.id;
const meKey = getGetMeQueryKey();
const check = () => page.getByRole("button", { name: "Check test address" });
const start = () => page.getByRole("button", { name: "Open test session" });
const address = () => page.getByTestId("editor-test-address");
const refresh = () => page.getByRole("button", { name: "Check session" });
const proceed = () => page.getByRole("button", { name: "Continue", exact: true });
const calls: { path: string; method: string; body: unknown; editor: string | null }[] = [];
const writes = () => calls.filter((c) => c.method === "POST");

function restored() {
  const editor = testKey();
  sessionStorage.setItem(storage, JSON.stringify({ actor: PETR.id, session: opened.id, editor }));
  return editor;
}

async function show(
  answer?: (path: string, method: string) => Response | Promise<Response> | undefined,
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", tester.permissions);
  client.setQueryData(meKey, tester);
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      location.origin,
    );
    const path = url.pathname;
    const method = init?.method ?? "GET";
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ path, method, body, editor: url.searchParams.get("editor_id") });
    const response = answer?.(path, method);
    if (response) return Promise.resolve(response);
    const data =
      path === "/api/v1/message-profiles/" + operations.id
        ? operations
        : path === "/api/v1/destinations/" + opsTarget.id
          ? opsTarget
          : path === targetPath
            ? checked
            : path === sessions
              ? opened
              : path === read
                ? published
                : undefined;
    return Promise.resolve(
      data ? reply(path === sessions ? 201 : 200, data) : reply(403, problem(403)),
    );
  });
  const onRestore = vi.fn();
  const onDestinationChanged = vi.fn();
  const view = (draft: MessageProfileDraft, current = true) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MessageTestPanel
          scope={operations.id}
          parents={{ profile: operations }}
          draft={draft}
          reply={draft.simulation?.event}
          current={current}
          onRestore={onRestore}
          onDestinationChanged={onDestinationChanged}
        />
      </QueryClientProvider>
    </I18nextProvider>
  );
  const screen = await render(view(testDraft));
  return {
    client,
    unmount: () => screen.unmount(),
    onRestore,
    onDestinationChanged,
    change: (draft: MessageProfileDraft, current = true) => screen.rerender(view(draft, current)),
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  calls.length = 0;
});

afterEach(() => {
  vi.restoreAllMocks();
  onlineManager.setOnline(true);
  sessionStorage.removeItem(storage);
});

test("an ordinary session opens only with the checked proof, same draft and explicit consent", async () => {
  const ordinary = { ...checked, is_test: false, confirmation_required: true };
  await show((path) => (path === targetPath ? reply(200, ordinary) : undefined));
  const help = page.getByRole("link", {
    name: "Learn more: Previewing and testing a draft (opens in a new tab)",
  });
  await expect.element(help).toHaveAttribute("data-docs", "field.editor_test");
  await check().click();
  await expect.element(start()).toBeDisabled();
  expect(writes()).toHaveLength(1);
  await page.getByRole("checkbox").click();
  await start().click();
  await expect.element(refresh()).toBeVisible();
  const editor = calls.find((c) => c.path === read)?.editor;
  expect(editor).toBeTruthy();
  expect(writes().map((c) => c.body)).toEqual([
    { destination_id: opsTarget.id, editor_id: editor },
    {
      destination_id: opsTarget.id,
      editor_id: editor,
      draft: testDraft,
      confirmation: checked.confirmation,
      acknowledge_ordinary: true,
    },
  ]);
  expect(JSON.parse(sessionStorage.getItem(storage) ?? "null")).toEqual({
    actor: PETR.id,
    editor,
    session: opened.id,
  });
});

test("a changed preview invalidates consent even when the same values return", async () => {
  const { change } = await show((path) =>
    path === targetPath
      ? reply(200, { ...checked, is_test: false, confirmation_required: true })
      : undefined,
  );
  await check().click();
  await page.getByRole("checkbox").click();
  await change({ ...testDraft, language: "ru" }, false);
  await change(testDraft);
  await expect.element(start()).not.toBeInTheDocument();
  await check().click();
  await expect.element(start()).toBeDisabled();
  expect(writes().map((c) => c.path)).toEqual([targetPath, targetPath]);
});

test("a late address cannot open a session for a different preview", async () => {
  let resolve!: (res: Response) => void;
  const waiting = new Promise<Response>((done) => {
    resolve = done;
  });
  const { change, client } = await show((path) => (path === targetPath ? waiting : undefined));
  await check().click();
  await expect.poll(() => writes()).toHaveLength(1);
  await change({ ...testDraft, language: "ru" });
  resolve(reply(200, checked));
  await expect.poll(() => client.isMutating()).toBe(0);
  await expect.element(check()).toBeEnabled();
  await expect.element(address()).not.toBeInTheDocument();
});

test("a changed Connection rejects the proof and requires another check", async () => {
  await show((path) =>
    path === sessions
      ? reply(409, { ...problem(409), code: "message_test_target_changed" })
      : undefined,
  );
  await check().click();
  await start().click();
  await expect.element(page.getByRole("alert")).toMatchTextContent("test address has changed");
  await expect.element(check()).toBeEnabled();
  await expect.element(start()).not.toBeInTheDocument();
  expect(sessionStorage.getItem(storage)).toBeNull();
});

test.each([403, 404, 409, 412, 501, 503])(
  "a refused restoration (%i) exposes no address or previous action",
  async (status) => {
    restored();
    await show((path) => (path === read ? reply(status, problem(status)) : undefined));
    if (status === 501)
      await expect.element(page.getByText(/Editor tests are unavailable/)).toBeVisible();
    else await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(address()).not.toBeInTheDocument();
    await expect.element(proceed()).not.toBeInTheDocument();
    expect(writes()).toEqual([]);
  },
);

test("restoration holds all controls for a fresh read, then rechecks Continue", async () => {
  const editor = restored();
  let resolve!: (res: Response) => void;
  const waiting = new Promise<Response>((done) => {
    resolve = done;
  });
  const { onRestore } = await show((path) =>
    path === read ? waiting.then((response) => response.clone()) : undefined,
  );
  await expect.poll(() => calls).toHaveLength(1);
  expect(calls[0]).toMatchObject({ path: read, editor });
  await expect.element(address()).not.toBeInTheDocument();
  await expect.element(page.getByRole("button")).not.toBeInTheDocument();
  resolve(reply(200, published));
  await expect
    .element(page.getByTestId("editor-test-count"))
    .toHaveTextContent("1 known message · 240 minutes left");
  await expect.element(address()).toMatchTextContent(checked.chat_id);
  await expect.element(refresh()).not.toBeInTheDocument();
  expect(onRestore).not.toHaveBeenCalled();
  await proceed().click();
  await expect.element(refresh()).toBeVisible();
  expect(onRestore).toHaveBeenCalledWith(checked);
  expect(calls.map((c) => c.path)).toEqual([read, read]);
});

test("Start new forgets the reference and leaves all previous messages untouched", async () => {
  const old = restored();
  await show();
  await page.getByRole("button", { name: "Start new" }).click();
  await expect.element(check()).toBeEnabled();
  expect(sessionStorage.getItem(storage)).toBeNull();
  expect(writes()).toEqual([]);
  await check().click();
  await expect.element(start()).toBeEnabled();
  expect(writes()[0]?.body).not.toMatchObject({ editor_id: old });
});

test.each(["flag", "refetch", "User", "permission"])(
  "loss of %s hides an active session",
  async (kind) => {
    restored();
    const { client } = await show();
    await proceed().click();
    await expect.element(refresh()).toBeVisible();
    if (kind === "flag") client.setQueryData(meKey, { ...tester, message_tests_ready: false });
    if (kind === "refetch") {
      await client
        .fetchQuery({
          queryKey: meKey,
          queryFn: () => Promise.reject(new Error("offline")),
          retry: false,
        })
        .catch(() => undefined);
    }
    if (kind === "User") seedSession(client, SERGEY, "admin", tester.permissions);
    if (kind === "permission") seedSession(client, PETR, "admin", ["templates:preview"]);
    await expect.element(address()).not.toBeInTheDocument();
    await expect.element(refresh()).not.toBeInTheDocument();
    expect(writes()).toEqual([]);
  },
);

test("a 501 stops checks for the lifetime of the editor", async () => {
  const { change } = await show((path) =>
    path === targetPath ? reply(501, problem(501)) : undefined,
  );
  await check().click();
  await expect.element(page.getByText(/Editor tests are unavailable/)).toBeVisible();
  await change({ ...testDraft, language: "ru" });
  await expect.element(check()).not.toBeInTheDocument();
  expect(writes()).toHaveLength(1);
});

const sendPath = read + "/operations";
const cleanupPath = read + "/cleanup";
const button = (name: string) => page.getByRole("button", { name, exact: true });
const review = () => button("Review cleanup");
const remove = () => button("Remove test messages");
const repeat = () => button("Repeat original request");
const repeatCleanup = () => button("Repeat original cleanup");

async function active(initial: MessageTestSession, resume?: string) {
  const editor = resume ?? restored();
  const wire: {
    session: MessageTestSession;
    answer?: (path: string) => Response | Promise<Response> | undefined;
  } = { session: initial };
  const panel = await show((path) => {
    const response = wire.answer?.(path);
    if (response) return response;
    if (path === read) return reply(200, wire.session);
    const latest = wire.session.last_operation;
    if (latest && path === sendPath + "/" + latest.id) return reply(200, latest);
    return undefined;
  });
  await proceed().click();
  await expect.element(refresh()).toBeVisible();
  return { ...panel, wire, editor };
}

async function reopen(panel: Awaited<ReturnType<typeof active>>) {
  await panel.unmount();
  await expect
    .poll(async () =>
      (await navigator.locks.query()).held?.some(
        (lock) => lock.name === "muster-editor-" + panel.editor,
      ),
    )
    .toBe(false);
  return active(panel.wire.session, panel.editor);
}

test.each([409, 403])(
  "an operation accepted before HTTP %i preserves its key across loss of access and reload",
  async (status) => {
    const original = await active(opened);
    const accepted: MessageTestOperation = {
      ...rootSent,
      state: "accepted",
      root_generation: 0,
      slot_revision: 0,
    };
    let denied = status === 403;
    original.wire.answer = (path) => {
      if (path === read && denied) return reply(403, problem(403));
      if (path !== sendPath) return undefined;
      original.wire.session = { ...opened, last_operation: accepted };
      return reply(status, problem(status));
    };
    await button("Send Root message").click();
    if (denied) {
      await expect.element(page.getByRole("alert")).toBeVisible();
      await expect.element(address()).not.toBeInTheDocument();
      denied = false;
      await refresh().click();
    }
    await expect.element(repeat()).toBeVisible();
    const reference = sessionStorage.getItem(storage);
    for (const field of [
      "mixed_statuses",
      "profile_id",
      "document",
      "confirmation",
      "acknowledge_duplicate",
    ])
      expect(reference).not.toContain(field);
    const resumed = await reopen(original);
    await resumed.change({ ...testDraft, language: "ru" });
    await expect.element(repeat()).not.toBeInTheDocument();
    await resumed.change(testDraft);
    await expect.element(repeat()).toBeVisible();
    expect(writes()).toHaveLength(1);
    resumed.wire.answer = (path) => {
      if (path !== sendPath) return undefined;
      resumed.wire.session = published;
      return reply(200, rootSent);
    };
    await repeat().click();
    await expect.element(button("Update Root message")).toBeVisible();
    expect(writes()[1]?.body).toEqual(writes()[0]?.body);
  },
);

test.each([409, 403])(
  "cleanup accepted before HTTP %i resumes the original selection after a late Telegram copy",
  async (status) => {
    const session: MessageTestSession = {
      ...published,
      target: { ...checked, channel: "telegram" },
      cleanup_revision: "original",
    };
    const original = await active(session);
    const late = { ...rootAddress, discussion_copy: true };
    let denied = false;
    original.wire.answer = (path) => {
      if (path === read && denied) return reply(403, problem(403));
      if (path !== cleanupPath) return undefined;
      original.wire.session = {
        ...session,
        cleanup_revision: "expanded",
        cleanup: cleanupState({ ...rootAddress, state: "accepted" }, late),
      };
      denied = status === 403;
      return reply(status, problem(status));
    };
    await review().click();
    await remove().click();
    await expect.element(page.getByRole("alert")).toBeVisible();
    if (denied) {
      await expect.element(address()).not.toBeInTheDocument();
      denied = false;
      await refresh().click();
    }
    await expect.element(repeatCleanup()).toBeVisible();
    const resumed = await reopen(original);
    await expect.element(repeatCleanup()).toBeVisible();
    await expect.element(review()).not.toBeInTheDocument();
    expect(writes()).toHaveLength(1);
    resumed.wire.answer = (path) => {
      if (path !== cleanupPath) return undefined;
      const cleanup = cleanupState({ ...rootAddress, state: "removed" }, late);
      resumed.wire.session = { ...original.wire.session, cleanup };
      return reply(200, cleanup);
    };
    await repeatCleanup().click();
    await expect.element(review()).toBeVisible();
    expect(writes()).toHaveLength(2);
    expect(writes()[0]?.body).toMatchObject({ cleanup_revision: "original" });
    expect(writes()[1]?.body).toEqual(writes()[0]?.body);
    await expect
      .element(page.getByTestId("editor-test-cleanup"))
      .toMatchTextContent("No removal attempted");
  },
);

test("recovery keeps the original MT and key but never carries duplicate consent across a reload", async () => {
  const first = await active(opened);
  first.wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    first.wire.session = { ...opened, last_operation: unknownRoot };
    return reply(200, unknownRoot);
  };
  const reviewNew = button("Review replacement · Root message");
  await button("Send Root message").click();
  await reviewNew.click();
  const next = await reopen(first);
  await next.change({ ...testDraft, language: "ru" });
  await expect.element(reviewNew).not.toBeInTheDocument();
  await next.change(testDraft);
  await expect.element(reviewNew).toBeVisible();
  await expect.element(button("Send new · Root message")).not.toBeInTheDocument();
  expect(writes()).toHaveLength(1);
  next.wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    const accepted: MessageTestOperation = {
      ...unknownRoot,
      id: "MT000000000003",
      state: "accepted",
      intent: "replace",
      replacement_available: false,
      duplicate_risk: false,
      reason: undefined,
    };
    next.wire.session = { ...opened, last_operation: accepted };
    return reply(200, accepted);
  };
  await reviewNew.click();
  await button("Send new · Root message").click();
  await expect.element(reviewNew).toBeVisible();
  await expect.element(repeat()).not.toBeInTheDocument();
  expect(sessionStorage.getItem(storage)).not.toContain("acknowledge_duplicate");
  const last = await reopen(next);
  await reviewNew.click();
  await button("Cancel").click();
  expect(writes()).toHaveLength(2);
  await reviewNew.click();
  last.wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    const op: MessageTestOperation = { ...rootSent, id: "MT000000000003", intent: "replace" };
    last.wire.session = { ...published, last_operation: op };
    return reply(200, op);
  };
  await repeat().click();
  await expect.element(button("Update Root message")).toBeVisible();
  expect(writes()[1]?.body).toMatchObject({
    replaces_operation_id: unknownRoot.id,
    acknowledge_duplicate: true,
  });
  expect(writes()[2]?.body).toEqual(writes()[1]?.body);
});

test("browser response loss checks MS and MT then repeats only the exact POST after an explicit click", async () => {
  const { wire, editor, change } = await active(opened);
  wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    wire.session = published;
    return writes().length === 1 ? Promise.reject(new TypeError("offline")) : reply(200, rootSent);
  };
  await button("Send Root message").click();
  await expect.element(repeat()).toBeVisible();
  expect(calls.slice(-3).map((c) => c.path)).toEqual([
    sendPath,
    read,
    sendPath + "/" + rootSent.id,
  ]);
  expect(writes()[0]?.body).toMatchObject({
    slot: "root",
    editor_id: editor,
    intent: "create",
    root_generation: 0,
    slot_revision: 0,
    draft: testDraft,
    operation_key: expect.any(String),
  });
  await change({ ...testDraft, language: "ru" });
  await expect.element(repeat()).not.toBeInTheDocument();
  await change(testDraft);
  onlineManager.setOnline(false);
  onlineManager.setOnline(true);
  await expect.element(repeat()).toBeVisible();
  expect(writes()).toHaveLength(1);
  await repeat().click();
  await expect.element(button("Update Root message")).toBeVisible();
  expect(writes()).toHaveLength(2);
  expect(writes()[1]?.body).toEqual(writes()[0]?.body);
});

test("cleanup of a confirmed address survives a lost send response, reload and a different preview", async () => {
  const original = await active(opened);
  original.wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    original.wire.session = published;
    return Promise.reject(new TypeError("offline"));
  };
  await button("Send Root message").click();
  await expect.element(repeat()).toBeVisible();
  const resumed = await reopen(original);
  await resumed.change({ ...testDraft, source: { example: "single_alert" } });
  await expect.element(page.getByText(/You can still remove messages/)).toBeVisible();
  await expect.element(repeat()).not.toBeInTheDocument();
  await expect.element(button("Update Root message")).not.toBeInTheDocument();
  await review().click();
  await expect.element(remove()).toBeVisible();
  await button("Cancel").click();
  await resumed.change(testDraft);
  await expect.element(repeat()).toBeVisible();
  await resumed.change({ ...testDraft, source: undefined }, false);
  resumed.wire.session = { ...published, cleanup_revision: "fresh" };
  await review().click();
  await expect.element(remove()).toBeVisible();
  expect(calls.slice(-2).map((call) => call.path)).toEqual([read, sendPath + "/" + rootSent.id]);
  expect(writes()).toHaveLength(1);
  resumed.wire.answer = (path) => {
    if (path !== cleanupPath) return undefined;
    const cleanup = cleanupState({ ...rootAddress, state: "unsupported" });
    resumed.wire.session = { ...published, cleanup, cleanup_revision: "complete" };
    return reply(200, cleanup);
  };
  await remove().click();
  await expect.element(page.getByTestId("editor-test-cleanup")).toBeVisible();
  await resumed.change(testDraft);
  await expect.element(repeat()).not.toBeInTheDocument();
  await expect.element(button("Update Root message")).not.toBeInTheDocument();
  expect(writes().map((call) => call.path)).toEqual([sendPath, cleanupPath]);
  expect(writes()[1]?.body).toEqual({
    editor_id: original.editor,
    operation_key: expect.any(String),
    cleanup_revision: "fresh",
  });
});

test.each(["accepted", "started"] as const)(
  "a lost response to an %s edit keeps cleanup blocked even with known addresses",
  async (state) => {
    const { wire, change } = await active(published);
    wire.answer = (path) => {
      if (path !== sendPath) return undefined;
      wire.session = { ...published, last_operation: { ...rootSent, intent: "update", state } };
      return Promise.reject(new TypeError("offline"));
    };
    await button("Update Root message").click();
    await expect
      .element(page.getByTestId("editor-test-operation"))
      .toMatchTextContent(state === "accepted" ? "Accepted" : "In progress");
    await expect.element(review()).not.toBeInTheDocument();
    await change({ ...testDraft, language: "ru" });
    await expect.element(repeat()).not.toBeInTheDocument();
    await expect.element(review()).not.toBeInTheDocument();
    await expect.element(remove()).not.toBeInTheDocument();
    expect(writes()).toHaveLength(1);
  },
);

test.each(["accepted", "started"] as const)(
  "cleanup review after a lost send stops if the fresh read finds %s removal",
  async (state) => {
    const { wire } = await active(opened);
    wire.answer = (path) => {
      if (path !== sendPath) return undefined;
      wire.session = published;
      return Promise.reject(new TypeError("offline"));
    };
    await button("Send Root message").click();
    await expect.element(repeat()).toBeVisible();
    wire.session = { ...published, cleanup: cleanupState({ ...rootAddress, state }) };
    await review().click();
    await expect.element(page.getByTestId("editor-test-cleanup")).toBeVisible();
    await expect.element(review()).not.toBeInTheDocument();
    await expect.element(remove()).not.toBeInTheDocument();
    await expect.element(repeat()).not.toBeInTheDocument();
    await expect.element(repeatCleanup()).not.toBeInTheDocument();
    expect(writes()).toHaveLength(1);
  },
);

test("only an interrupted accepted request can continue, while started can only be read", async () => {
  const { wire } = await active(opened);
  wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    const op: MessageTestOperation = {
      ...rootSent,
      slot_revision: 0,
      root_generation: 0,
      state: writes().length === 1 ? "accepted" : "started",
    };
    wire.session = { ...opened, last_operation: op };
    return reply(200, op);
  };
  await button("Send Root message").click();
  await repeat().click();
  await expect.element(page.getByText(/In progress/)).toBeVisible();
  await expect.element(repeat()).not.toBeInTheDocument();
  await expect.element(button("Send Root message")).not.toBeInTheDocument();
  wire.session = published;
  await refresh().click();
  await expect.element(button("Update Root message")).toBeVisible();
  expect(writes()).toHaveLength(2);
  expect(writes()[1]?.body).toEqual(writes()[0]?.body);
});

test("a server-side unknown at zero offers only confirmed replacement, with no call on cancellation", async () => {
  const { wire } = await active(opened);
  wire.answer = (path) => {
    if (path !== sendPath) return undefined;
    const op: MessageTestOperation =
      writes().length === 1
        ? unknownRoot
        : { ...rootSent, id: "MT000000000011", intent: "replace" };
    wire.session = { ...(op.state === "unknown" ? opened : published), last_operation: op };
    return reply(200, op);
  };
  await button("Send Root message").click();
  const reviewNew = button("Review replacement · Root message");
  await reviewNew.click();
  const before = calls.length;
  await button("Cancel").click();
  expect(calls).toHaveLength(before);
  await expect.element(button("Send Root message")).not.toBeInTheDocument();
  await expect.element(repeat()).not.toBeInTheDocument();
  await reviewNew.click();
  await button("Send new · Root message").click();
  await expect.element(button("Update Root message")).toBeVisible();
  expect(writes()).toHaveLength(2);
  expect(writes()[1]?.body).toMatchObject({
    replaces_operation_id: unknownRoot.id,
    intent: "replace",
    slot: "root",
    slot_revision: 0,
    root_generation: 0,
    draft: testDraft,
    acknowledge_duplicate: true,
  });
});

test("an unsupported Bridge edit obtains a refusal before offering a reply replacement", async () => {
  const session: MessageTestSession = {
    ...replied,
    target: {
      ...checked,
      channel: "bridge",
      capabilities: { ...checked.capabilities, edit_reply: false },
    },
  };
  const { wire, change } = await active(session);
  await change({ ...testDraft, channel: "bridge" });
  wire.answer = (path) => {
    if (path === "/api/v1/destinations/" + opsTarget.id)
      return reply(200, { ...opsTarget, type: "bridge" });
    if (path !== sendPath) return undefined;
    const op: MessageTestOperation = {
      ...replySent,
      id: "MT000000000003",
      intent: "update",
      state: "failed",
      reason: "unsupported",
      duplicate_risk: true,
      replacement_available: true,
    };
    wire.session = { ...session, reply_operations: [op] };
    return reply(200, op);
  };
  await button("Update Reminder").click();
  await expect.element(button("Review replacement · Reminder")).toBeVisible();
  await expect.element(page.getByText(/does not support this edit/)).toBeVisible();
  expect(writes()).toHaveLength(1);
  expect(writes()[0]?.body).toMatchObject({ slot: "reminder", slot_revision: 1, intent: "update" });
});

test("a changed preview A to B to A aborts the old checks before any write", async () => {
  const { wire, change } = await active(published);
  let finish!: (response: Response) => void;
  const waiting = new Promise<Response>((done) => {
    finish = done;
  });
  const checkProfile = "/api/v1/message-profiles/" + operations.id;
  wire.answer = (path) => (path === checkProfile ? waiting : undefined);
  await button("Update Root message").click();
  await expect.poll(() => calls.at(-1)?.path).toBe(checkProfile);
  await change({ ...testDraft, language: "ru" }, false);
  await change(testDraft);
  finish(reply(200, operations));
  await expect.element(button("Update Root message")).toBeVisible();
  expect(writes()).toEqual([]);
});

test("a refused parent revision or offline click cannot queue a send on reconnect", async () => {
  const { wire } = await active(opened);
  wire.answer = (path) =>
    path === "/api/v1/message-profiles/" + operations.id
      ? reply(200, { ...operations, etag: '"new"' })
      : undefined;
  await button("Send Root message").click();
  await expect.element(page.getByRole("alert")).toBeVisible();
  wire.answer = undefined;
  onlineManager.setOnline(false);
  await button("Send Root message").click();
  onlineManager.setOnline(true);
  await expect.element(refresh()).toBeVisible();
  expect(writes()).toEqual([]);
});

test("a cleanup without a known address reports the unlocated send even with no accepted history", async () => {
  const { wire } = await active({ ...opened, last_operation: unknownRoot });
  wire.answer = (path) =>
    path === cleanupPath ? reply(200, { ...cleanupState(), unlocated_count: 1 }) : undefined;
  await review().click();
  await remove().click();
  const result = page.getByTestId("editor-test-cleanup");
  await expect.element(result).toMatchTextContent("No known addresses left to clean up.");
  await expect
    .element(result)
    .toMatchTextContent("1 send without a known address cannot be cleaned up.");
  await expect.element(repeatCleanup()).not.toBeInTheDocument();
});

test.each(["late Telegram copy", "concurrent edit", "first send after empty selection"])(
  "cleanup refreshes before confirmation and requires a new decision after 409 for %s",
  async (race) => {
    const initial: MessageTestSession =
      race === "first send after empty selection"
        ? opened
        : race === "late Telegram copy"
          ? { ...published, target: { ...checked, channel: "telegram" } }
          : published;
    const { wire, editor } = await active(initial);
    wire.session = { ...initial, cleanup_revision: "fresh" };
    await review().click();
    await expect.element(remove()).toBeVisible();
    expect(calls.at(-1)?.path).toBe(read);
    const count = calls.length;
    await button("Cancel").click();
    expect(calls).toHaveLength(count);
    await review().click();
    wire.answer = (path) => {
      if (path !== cleanupPath) return undefined;
      const items =
        race === "late Telegram copy"
          ? [rootAddress, { ...rootAddress, discussion_copy: true }]
          : [{ ...rootAddress, slot_revision: race === "concurrent edit" ? 2 : 1 }];
      wire.session = {
        ...published,
        target: initial.target,
        cleanup_revision: "changed",
        root_revision: items[0]?.slot_revision ?? 1,
        cleanup: cleanupState(...items),
      };
      return writes().length === 1
        ? reply(409, problem(409, { code: "message_test_slot_conflict" }))
        : reply(200, wire.session.cleanup);
    };
    await remove().click();
    await expect.element(page.getByRole("alert")).toMatchTextContent("session changed");
    await expect.element(remove()).not.toBeInTheDocument();
    await expect.element(review()).toBeVisible();
    expect(writes()).toHaveLength(1);
    expect(writes()[0]?.body).toMatchObject({ cleanup_revision: "fresh", editor_id: editor });
    expect(calls.at(-1)?.path).toBe(read);
    if (race === "late Telegram copy")
      await expect.element(page.getByText("Discussion copy", { exact: false })).toBeVisible();
    await review().click();
    await remove().click();
    await expect.element(review()).toBeVisible();
    expect(writes()[1]?.body).toMatchObject({ cleanup_revision: "changed" });
    const first = writes()[0]?.body;
    if (!first || typeof first !== "object" || !("operation_key" in first))
      throw new Error("Missing first cleanup key");
    expect(writes()[1]?.body).not.toMatchObject({ operation_key: first.operation_key });
  },
);

test.each(["lost response", "accepted"])(
  "cleanup with %s reuses its initial key and revision despite a new address",
  async (kind) => {
    const { wire } = await active(published);
    wire.answer = (path) => {
      if (path !== cleanupPath) return undefined;
      const first = writes().length === 1;
      const cleanup = cleanupState({ ...rootAddress, state: first ? "accepted" : "retryable" });
      wire.session = { ...published, cleanup_revision: "later", cleanup };
      return first && kind === "lost response"
        ? Promise.reject(new TypeError("offline"))
        : reply(200, cleanup);
    };
    await review().click();
    await remove().click();
    await expect.element(repeatCleanup()).toBeVisible();
    expect(calls.at(-1)?.path).toBe(read);
    await repeatCleanup().click();
    await expect.element(review()).toBeVisible();
    expect(writes()[0]?.body).toMatchObject({ cleanup_revision: "first" });
    expect(writes()[1]?.body).toEqual(writes()[0]?.body);
    await review().click();
    await remove().click();
    await expect.element(review()).toBeVisible();
    expect(writes()[2]?.body).toMatchObject({ cleanup_revision: "later" });
  },
);

test("loss of sample rights after an uncertain edit hides the old session and cleanup", async () => {
  const { wire } = await active(published);
  wire.answer = (path) => {
    if (path === sendPath)
      return reply(200, { ...unknownRoot, intent: "update", slot_revision: 1, root_generation: 1 });
    if (path === read) return reply(403, problem(403));
    return undefined;
  };
  await button("Update Root message").click();
  await expect.element(page.getByRole("alert")).toBeVisible();
  await expect.element(address()).not.toBeInTheDocument();
  await expect.element(review()).not.toBeInTheDocument();
  await expect.element(button("Update Root message")).not.toBeInTheDocument();
  expect(writes()).toHaveLength(1);
});

test.each(["removed", "absent", "removed_or_absent"] as const)(
  "cleanup shows only the server's remaining time after %s",
  async (state) => {
    const { wire } = await active({ ...published, remaining_seconds: 600 });
    wire.answer = (path) => {
      if (path !== cleanupPath) return undefined;
      const cleanup = cleanupState({ ...rootAddress, state });
      wire.session = {
        ...published,
        cleanup,
        remaining_seconds: state === "removed" ? 14400 : 600,
      };
      return reply(200, cleanup);
    };
    await review().click();
    await remove().click();
    await expect.element(page.getByTestId("editor-test-cleanup")).toBeVisible();
    await expect
      .element(page.getByTestId("editor-test-count"))
      .toMatchTextContent(state === "removed" ? "240 minutes left" : "10 minutes left");
    await expect.element(button("Update Root message")).not.toBeInTheDocument();
    await expect.element(button("Send Reminder")).not.toBeInTheDocument();
  },
);
