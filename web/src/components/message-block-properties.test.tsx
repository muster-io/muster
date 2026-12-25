// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";
import { page } from "vitest/browser";

import { action, field, showBlock } from "../test/fixtures/message-blocks";

test("Information orders fields, including a named label, with independent icons and captions", async () => {
  const { value } = await showBlock("information");
  await field("Fields").selectOptions("severity");
  await action("Move Severity up").click();
  await field("Fields").selectOptions("label:");
  await field("Label name").fill("cluster");
  await field("Field captions").selectOptions("severity");
  await field("Field captions · Severity").fill("Level");
  await field("Field icons").selectOptions("started_at");
  await field("Field icons · Started").fill("🕰");
  expect(value()).toEqual({
    fields: ["severity", "started_at", "label:cluster"],
    captions: { severity: "Level" },
    icons: { started_at: "🕰" },
  });
  await action("Reset Fields").click();
  expect(value()).toEqual({ captions: { severity: "Level" }, icons: { started_at: "🕰" } });
});

test("Service information can hide a field or its time, independently of required warnings", async () => {
  const { value } = await showBlock("service", { fields: ["owner", "maintenance"] });
  await expect.element(page.getByText(/Required warnings/)).toBeVisible();
  await action("Remove Owner").click();
  await field("Show time").selectOptions("no");
  await expect.element(field("Priority when shortening")).not.toBeInTheDocument();
  await expect.element(field("Field captions")).not.toBeInTheDocument();
  expect(value()).toEqual({ fields: ["maintenance"], show_time: false });
});

test("Buttons edits visibility only, preserving an explicit false", async () => {
  const { value } = await showBlock("buttons");
  await expect.element(page.getByText(/Destination keeps/)).toBeVisible();
  await field("Show block").selectOptions("no");
  expect(value()).toEqual({ enabled: false });
  expect(page.getByRole("combobox").elements()).toHaveLength(1);
  await action("Reset Show block").click();
  expect(value()).toEqual({});
});

test("a reader sees the translated setting and a distinct Route source, without editing actions", async () => {
  await showBlock(
    "labels",
    { source: "route" },
    { readOnly: true, language: "ru", preview: { source: "common" } },
  );
  await expect.element(page.getByRole("heading")).toHaveTextContent("Метки маршрута");
  await expect.element(page.getByText("Источник меток")).toBeVisible();
  await expect.element(page.getByText(/Маршрут.*Общие метки/)).toBeVisible();
  await expect.element(page.getByRole("combobox")).not.toBeInTheDocument();
  await expect.element(page.getByRole("button")).not.toBeInTheDocument();
});

test.each(["en", "ru"] as const)(
  "a hidden common list exposes its effective Route values in %s",
  async (language) => {
    await showBlock(
      "alerts",
      { enabled: false, limit: 5 },
      {
        readOnly: true,
        language,
        preview: { enabled: true, limit: 7 },
      },
    );
    const effective = page.getByTestId("effective-settings");
    await expect
      .element(effective.getByRole("heading"))
      .toHaveTextContent(
        language === "en"
          ? "Effective settings in the preview"
          : "Действующие настройки в предпросмотре",
      );
    await expect
      .element(
        effective.getByText(language === "en" ? "Alert limit" : "Лимит алертов", { exact: true }),
      )
      .toBeVisible();
    const limit = effective.element().querySelector('[data-setting="limit"]');
    expect(limit?.querySelector("p")?.textContent).toBe("7");
    expect(limit?.querySelector("span")?.textContent).toBe(language === "en" ? "Route" : "Маршрут");
    await expect.element(page.getByRole("combobox")).not.toBeInTheDocument();
  },
);
