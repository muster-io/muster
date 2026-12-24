// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { afterEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";

import { action, field, showBlock } from "../test/fixtures/message-blocks";
import { reply } from "../test/fixtures/schedules";

afterEach(() => {
  vi.restoreAllMocks();
});

const rule = { id: "KR000000000002", name: "Explore" };
const links = {
  id: "MB000000000018",
  kind: "links",
  settings: { enabled: false, placement: "shared", rules: [rule.id] },
};

test("Thread visibility and placement inherit and reset independently without their own rules", async () => {
  const read = vi.spyOn(window, "fetch");
  const { value } = await showBlock("thread", {}, { links, canReadRules: true });
  const enabled = field("Show links in the Thread");
  const placement = field("Link placement");
  await expect.element(enabled).toHaveValue("no");
  await expect.element(placement).toHaveValue("shared");
  await action("Pin Show links in the Thread").click();
  await placement.selectOptions("label");
  expect(value()).toEqual({ links_enabled: false, placement: "label" });
  await action("Reset Show links in the Thread").click();
  expect(value()).toEqual({ placement: "label" });
  await enabled.selectOptions("yes");
  await placement.selectOptions("beside_alert");
  expect(value()).toEqual({ links_enabled: true, placement: "beside_alert" });
  await action("Reset Link placement").click();
  expect(value()).toEqual({ links_enabled: true });
  await expect.element(placement).toHaveValue("shared");
  await expect.element(field("Link rules")).not.toBeInTheDocument();
  expect(read).not.toHaveBeenCalled();
});

test("only selecting rules loads all pages, and empty differs from all", async () => {
  const read = vi
    .spyOn(window, "fetch")
    .mockResolvedValueOnce(reply(200, { items: [], next_cursor: "another" }))
    .mockResolvedValueOnce(reply(200, { items: [rule], next_cursor: null }));
  const { value } = await showBlock("links", {}, { canReadRules: true });
  await expect.element(field("Link placement")).toHaveValue("beside_alert");
  await field("Link placement").selectOptions("shared");
  expect(read).not.toHaveBeenCalled();
  await field("Link rules").selectOptions("selected");
  const pick = page.getByRole("checkbox", { name: rule.name });
  await pick.click();
  expect(read).toHaveBeenCalledTimes(2);
  expect(value()).toEqual({ placement: "shared", rules: [rule.id] });
  await pick.click();
  expect(value()).toEqual({ placement: "shared", rules: [] });
  await field("Link rules").selectOptions("all");
  expect(value()).toEqual({ placement: "shared", rules: "all" });
});

test("without Link rule access, selection is disabled and no lookup occurs", async () => {
  const read = vi.spyOn(window, "fetch");
  const { value } = await showBlock("links");
  await expect
    .element(page.getByRole("option", { name: "Choose individual rules" }))
    .toBeDisabled();
  await field("Link placement").selectOptions("label");
  expect(value()).toEqual({ placement: "label" });
  expect(read).not.toHaveBeenCalled();
});
