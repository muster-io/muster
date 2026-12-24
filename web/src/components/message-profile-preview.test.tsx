// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { commonLabels, operations, profilePreview } from "../test/fixtures/message-profiles";
import { reply } from "../test/fixtures/schedules";
import { MessageProfilePreview, useProfilePreview } from "./message-profile-preview";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(() => {
  vi.restoreAllMocks();
});

function Pending() {
  const [revision, setRevision] = useState("old");
  const { result } = useProfilePreview(
    {
      document: operations.document,
      profile_id: operations.id,
      channel: "mattermost",
      profile_etag: revision,
    },
    true,
  );
  return (
    <>
      <button type="button" onClick={() => setRevision("new")}>
        change
      </button>
      <p role="status">{result?.output}</p>
    </>
  );
}

test("a delayed preview cannot replace the latest result even when the transport ignores cancellation", async () => {
  let finish!: (response: Response) => void;
  const delayed = new Promise<Response>((done) => {
    finish = done;
  });
  const fetch = vi
    .spyOn(window, "fetch")
    .mockImplementationOnce(() => delayed)
    .mockResolvedValueOnce(reply(200, profilePreview("second")));
  const client = new QueryClient();
  await render(
    <QueryClientProvider client={client}>
      <Pending />
    </QueryClientProvider>,
  );
  await expect.poll(() => fetch.mock.calls.length).toBe(1);
  await page.getByRole("button", { name: "change" }).click();
  await expect.element(page.getByRole("status")).toHaveTextContent("second");
  expect(fetch.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
  finish(reply(200, profilePreview("first")));
  await delayed;
  await expect.poll(() => client.isFetching()).toBe(0);
  await expect.element(page.getByRole("status")).toHaveTextContent("second");
  expect(fetch).toHaveBeenCalledTimes(2);
});

test("diagnostics select the exact occurrence and untrusted output never becomes markup", async () => {
  const result = profilePreview("<b>&lt;img src=x&gt;</b>");
  result.format = "html";
  result.budget = { ...result.budget, unit: "utf16_after_html", minimum: true };
  result.diagnostics.push({ block_id: commonLabels, stage: "optional", reason: "truncated" });
  const select = vi.fn();
  await render(
    <I18nextProvider i18n={i18n}>
      <MessageProfilePreview result={result} selected={commonLabels} onSelect={select} />
    </I18nextProvider>,
  );
  await expect.element(page.getByRole("status")).toMatchTextContent("12 of 100 UTF-16 units");
  await expect.element(page.getByRole("status")).toMatchTextContent("Only required content fits");
  await expect
    .element(page.getByRole("button", { name: "Heading" }))
    .toHaveTextContent("<img src=x>");
  expect(page.getByTestId("profile-preview").element().querySelector("img")).toBeNull();
  await expect
    .element(page.getByRole("button", { name: "Common Labels", exact: true }))
    .toHaveAttribute("aria-pressed", "true");
  await page.getByRole("button", { name: /optional.*truncated/ }).click();
  expect(select).toHaveBeenCalledWith(commonLabels);
  await page.getByText("Technical output").click();
  await expect.element(page.getByTestId("profile-preview")).toMatchTextContent("&lt;img src=x&gt;");
});
