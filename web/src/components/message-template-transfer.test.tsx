// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider, onlineManager } from "@tanstack/react-query";
import { afterEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMessageProfileQueryKey } from "../api/gen/endpoints/message-profiles/message-profiles";
import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { MessageProfileDraft } from "../api/gen/model";
import i18n from "../i18n";
import { defaults, operations, opsRoute, profilePreview } from "../test/fixtures/message-profiles";
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- position the dialog above Base UI's inert backdrop
import "../styles.css";
import { MessageTemplateTransfer } from "./message-template-transfer";

const source = "Pager notice";
const sample = { channel: "mattermost", language: "en", destinationId: "", groupId: "" } as const;
const profile = { ...operations, document: { ...operations.document, ack_timeout_notice: source } };
const route = {
  ...opsRoute,
  message_profile: { profile_id: operations.id },
  policy: { ...opsRoute.policy, templates: { ack_timeout_notice: source } },
};
const button = (name: string) => page.getByRole("button", { name, exact: true });
const path = "/api/v1/routes/" + route.id;
const catalogue = "/api/v1/message-profiles";
const saved = { ...profile, id: "MP000000000009", name: "Saved copy", etag: '"5"' };

afterEach(() => {
  vi.restoreAllMocks();
  onlineManager.setOnline(true);
});

async function show(
  problemKind: "source" | "sample" | "impact" | "version" | "ok",
  readSaved?: () => Promise<Response>,
  previewChanged?: Promise<Response>,
) {
  await i18n.changeLanguage("en");
  const writes: unknown[] = [];
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: true });
  seedSession(client, PETR, "admin", [
    "message-profiles:read",
    "message-profiles:write",
    "routes:read",
    "routes:write",
    "templates:preview",
  ]);
  const comparisons: Partial<MessageProfileDraft>[] = [];
  vi.spyOn(window, "fetch").mockImplementation((url, init) => {
    const method = init?.method ?? "GET";
    const key = new URL(
      typeof url === "string" ? url : url instanceof URL ? url.href : url.url,
      location.origin,
    ).pathname;
    const body: Partial<MessageProfileDraft> =
      typeof init?.body === "string" ? JSON.parse(init.body) : {};
    if (key === "/api/v1/template-previews")
      return Promise.resolve(
        reply(200, {
          output: source,
          format: "markdown",
          sample: problemKind === "sample" ? "stored_snapshot" : "example",
          valid: true,
          errors: [],
        }),
      );
    if (key === "/api/v1/message-profile-previews") {
      comparisons.push(body);
      if (previewChanged && body.profile_etag === '"6"') return previewChanged;
      return Promise.resolve(
        reply(200, {
          ...profilePreview(source),
          profile_etag: body.profile_etag,
          thread_event: { kind: "ack_timeout", degraded: problemKind === "source", notice: source },
        }),
      );
    }
    if (key === "/api/v1/message-profile-changes/preview") {
      const parent = {
        owning_team_id: null,
        profile_id: profile.id,
        effective_profile_id: profile.id,
      };
      return Promise.resolve(
        reply(200, {
          action: "assign_route",
          target_id: route.id,
          etag: route.etag,
          organization_id: "RG000000000001",
          organization_etag: '"1"',
          default_profile_id: defaults.default_message_profile_id,
          new_default_profile_id: defaults.default_message_profile_id,
          complete: true,
          applied: false,
          confirmation: "current",
          profiles: [
            { id: profile.id, etag: profile.etag },
            { id: saved.id, etag: comparisons.at(-1)?.profile_etag },
          ],
          teams: [],
          routes: [
            {
              id: route.id,
              etag: route.etag,
              effect: "replace",
              before: parent,
              after: { ...parent, profile_id: saved.id, effective_profile_id: saved.id },
            },
          ],
        }),
      );
    }
    if (method === "GET") {
      if (key === "/api/v1/routes") return Promise.resolve(reply(200, { items: [route] }));
      if (key === catalogue)
        return Promise.resolve(
          reply(200, { ...defaults, items: [profile, saved], next_cursor: null }),
        );
      if (key === catalogue + "/" + profile.id) return Promise.resolve(reply(200, profile));
      if (key === catalogue + "/" + saved.id)
        return readSaved?.() ?? Promise.resolve(reply(200, saved));
      if (key === path) return Promise.resolve(reply(200, route));
    }
    writes.push({ key, method, body });
    if (key === catalogue && method === "POST") return Promise.resolve(reply(201, saved));
    if (key === path && method === "PUT") {
      if (problemKind === "impact")
        return Promise.resolve(reply(409, problem(409, { code: "profile_impact_required" })));
      return Promise.resolve(reply(412, problem(412)));
    }
    return Promise.resolve(reply(403, problem(403)));
  });
  await render(
    <QueryClientProvider client={client}>
      <MessageTemplateTransfer
        route={route}
        profile={profile}
        observed={{ profile, route, defaultId: defaults.default_message_profile_id }}
        sample={sample}
        disabled={false}
        onDestinationChanged={vi.fn()}
        onChanged={vi.fn()}
      />
    </QueryClientProvider>,
  );
  await button("Transfer template").click();
  return { writes, client, comparisons };
}

test.each(["source", "sample"] as const)("a mismatched %s blocks a transfer", async (kind) => {
  const { writes } = await show(kind);
  await expect.element(page.getByRole("alert")).toMatchTextContent("The same sample");
  await expect.element(button("Save independent profile")).not.toBeInTheDocument();
  await button("Cancel").click();
  expect(writes).toEqual([]);
});

test.each(["impact", "version"] as const)(
  "a partial save with a refused %s never clears the original slot",
  async (kind) => {
    const { writes } = await show(kind);
    await page.getByLabelText("Profile name", { exact: true }).fill("Saved copy");
    await button("Save independent profile").click();
    await expect.element(page.getByRole("dialog")).toMatchTextContent("Saved Saved copy");
    const assign = button("Assign Saved copy to this Route");
    await assign.click();
    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(assign).toBeDisabled();
    await expect
      .element(page.getByLabelText("Profile name", { exact: true }))
      .toHaveValue("Saved copy");
    expect(writes).toHaveLength(2);
    expect(writes[1]).toMatchObject({
      method: "PUT",
      key: path,
      body: { message_profile: { profile_id: "MP000000000009" }, policy: route.policy },
    });
    await expect
      .element(button("Disable the Route template for Ack timeout notice"))
      .not.toBeInTheDocument();
  },
);

test("after a refused assignment only a fresh, successful comparison can open confirmation", async () => {
  let finish!: (response: Response) => void;
  const delayed = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  const { client, comparisons, writes } = await show("impact", undefined, delayed);
  await page.getByLabelText("Transfer to").selectOptions("existing");
  await page.getByLabelText("Message profile", { exact: true }).selectOptions(saved.id);
  await button("Assign Saved copy to this Route").click();
  await expect.element(page.getByRole("alert")).toMatchTextContent("needs impact confirmation");
  const review = button("Review changes");
  const confirm = button("Confirm changes");
  await review.click();
  await expect.element(confirm).toBeEnabled();
  const key = getGetMessageProfileQueryKey(saved.id);
  client.setQueryData(key, { ...saved, etag: '"6"' });
  await expect.poll(() => comparisons.at(-1)?.profile_etag).toBe('"6"');
  await expect.element(confirm).not.toBeInTheDocument();
  await expect.element(review).not.toBeInTheDocument();
  finish(
    reply(200, {
      ...profilePreview(source),
      profile_etag: '"6"',
      thread_event: { kind: "ack_timeout", degraded: true, notice: source },
    }),
  );
  await expect.element(page.getByText(/The same sample/)).toBeVisible();
  await expect.element(review).not.toBeInTheDocument();
  await expect.element(confirm).not.toBeInTheDocument();
  client.setQueryData(key, { ...saved, etag: '"7"' });
  await expect.poll(() => comparisons.at(-1)?.profile_etag).toBe('"7"');
  await expect.element(review).toBeEnabled();
  await expect.element(confirm).not.toBeInTheDocument();
  await review.click();
  await expect.element(confirm).toBeEnabled();
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ method: "PUT", key: path });
});

test("a match needs an explicit review and offline confirmation cannot queue a later write", async () => {
  const { writes } = await show("ok");
  await page.getByLabelText("Transfer to").selectOptions("assigned");
  const disable = button("Disable the Route template for Ack timeout notice");
  await expect.element(disable).toBeEnabled();
  expect(writes).toEqual([]);
  onlineManager.setOnline(false);
  await disable.click();
  await expect.element(page.getByRole("alert")).toMatchTextContent("offline");
  await button("Cancel").click();
  onlineManager.setOnline(true);
  expect(writes).toEqual([]);
});

test.each([true, false])(
  "a late target check cannot assign a new version even when the template still matches (%s)",
  async (matches) => {
    let finish!: (response: Response) => void;
    const delayed = new Promise<Response>((resolve) => {
      finish = resolve;
    });
    const next = {
      ...saved,
      etag: '"6"',
      document: matches ? saved.document : operations.document,
    };
    let reads = 0;
    const { writes, client, comparisons } = await show("ok", () => {
      reads++;
      if (reads === 2) return delayed;
      return Promise.resolve(reply(200, reads === 1 ? saved : next));
    });
    await page.getByLabelText("Transfer to").selectOptions("existing");
    await page.getByLabelText("Message profile", { exact: true }).selectOptions(saved.id);
    const assign = button("Assign Saved copy to this Route");
    await assign.click();
    await expect.poll(() => reads).toBe(2);
    const queryKey = getGetMessageProfileQueryKey(saved.id);
    await client.refetchQueries({ queryKey });
    if (matches) await expect.poll(() => comparisons.at(-1)?.profile_etag).toBe(next.etag);
    else await expect.element(page.getByRole("alert")).toMatchTextContent("does not provide");
    finish(reply(200, saved));
    await expect.poll(() => client.isMutating()).toBe(0);
    expect(writes).toEqual([]);
    if (!matches) {
      await expect.element(assign).not.toBeInTheDocument();
      client.setQueryData(queryKey, { ...saved, etag: '"7"' });
      await expect.poll(() => comparisons.at(-1)?.profile_etag).toBe('"7"');
    }
    await expect.element(assign).toBeEnabled();
    expect(writes).toEqual([]);
  },
);
