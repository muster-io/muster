// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider, onlineManager } from "@tanstack/react-query";
import { afterEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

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

afterEach(() => {
  vi.restoreAllMocks();
  onlineManager.setOnline(true);
});

async function show(problemKind: "source" | "sample" | "impact" | "version" | "ok") {
  await i18n.changeLanguage("en");
  const writes: unknown[] = [];
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", [
    "message-profiles:read",
    "message-profiles:write",
    "routes:read",
    "routes:write",
    "templates:preview",
  ]);
  const saved = { ...profile, id: "MP000000000009", name: "Saved copy", etag: '"5"' };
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
    if (key === "/api/v1/message-profile-previews")
      return Promise.resolve(
        reply(200, {
          ...profilePreview(source),
          profile_etag: body.profile_etag,
          thread_event: { kind: "ack_timeout", degraded: problemKind === "source", notice: source },
        }),
      );
    if (method === "GET") {
      if (key === catalogue)
        return Promise.resolve(
          reply(200, { ...defaults, items: [profile, saved], next_cursor: null }),
        );
      if (key === catalogue + "/" + profile.id) return Promise.resolve(reply(200, profile));
      if (key === catalogue + "/" + saved.id) return Promise.resolve(reply(200, saved));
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
        sample={sample}
        disabled={false}
        onChanged={vi.fn()}
      />
    </QueryClientProvider>,
  );
  await button("Transfer template").click();
  return writes;
}

test.each(["source", "sample"] as const)("a mismatched %s blocks a transfer", async (kind) => {
  const writes = await show(kind);
  await expect.element(page.getByRole("alert")).toMatchTextContent("The same sample");
  await expect.element(button("Save independent profile")).not.toBeInTheDocument();
  await button("Cancel").click();
  expect(writes).toEqual([]);
});

test.each(["impact", "version"] as const)(
  "a partial save with a refused %s never clears the original slot",
  async (kind) => {
    const writes = await show(kind);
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

test("a match needs an explicit review and offline confirmation cannot queue a later write", async () => {
  const writes = await show("ok");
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
