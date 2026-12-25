// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useState } from "react";
import { expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { editLayer } from "../lib/message-profile-layers";
import { type EditorDraft, editorDraft } from "../lib/message-profile-state";
import { alerts, operations, profilePreview } from "../test/fixtures/message-profiles";
import { MessageThreadStyle } from "./message-thread-style";

const initial = {
  ...operations,
  document: {
    blocks: [
      { id: alerts, kind: "alerts", settings: { format: "d", enabled: false, limit: 7 } },
      {
        id: "MB000000000081",
        kind: "links",
        settings: { rules: ["KR000000000088"], placement: "shared" },
      },
    ],
    thread: { show_resolved: false },
  },
};
function Editor({ editable, start }: { editable: boolean; start?: EditorDraft }) {
  const [draft, setDraft] = useState<EditorDraft>(() => start ?? editorDraft(initial));
  const target = editLayer(draft, "profile_channel", "telegram");
  const preview = profilePreview();
  preview.thread_sources = { limit: "profile", show_resolved: "profile" };
  preview.thread = { limit: 7, show_resolved: false };
  return (
    <>
      <MessageThreadStyle
        editor={target}
        editable={editable}
        preview={preview}
        onChange={setDraft}
        disabled={false}
      />
      <output>{JSON.stringify(target.current ?? {})}</output>
    </>
  );
}

const button = (name: string) => page.getByRole("button", { name, exact: true });

test.each(["en", "ru"])("Heading alone explains missing Thread blocks in %s", async (language) => {
  await i18n.changeLanguage(language);
  const heading = { id: "MB000000000011", kind: "heading", settings: {} };
  await render(<Editor editable start={{ document: { blocks: [heading] } }} />);
  const panel = page.getByTestId("thread-settings");
  await expect
    .element(panel)
    .toMatchTextContent(language === "ru" ? "добавьте блок «Алерты»" : "Add an Alerts block");
  await expect
    .element(panel)
    .toMatchTextContent(language === "ru" ? "добавьте блок «Ссылки»" : "Add a Links block");
  await expect.element(panel.getByRole("combobox")).not.toBeInTheDocument();
});

test("a Thread can independently show both blocks hidden in the Root message", async () => {
  await i18n.changeLanguage("en");
  const blocks = initial.document.blocks.map((block) => ({
    ...block,
    settings: { ...block.settings, enabled: false },
  }));
  await render(<Editor editable start={{ document: { blocks } }} />);
  const rows = page.getByLabelText("Show Alert rows in replies");
  const links = page.getByLabelText("Show links in the Thread");
  await expect.element(rows).toHaveValue("yes");
  await expect.element(links).toHaveValue("no");
  await rows.selectOptions("no");
  await links.selectOptions("yes");
  await expect
    .element(page.getByRole("status"))
    .toHaveTextContent(JSON.stringify({ thread: { enabled: false, links_enabled: true } }));
  await rows.selectOptions("yes");
  await expect.element(page.getByLabelText("Alert limit")).toHaveValue(7);
  await expect.element(links).toHaveValue("yes");
});

test.each(["firing", "resolved"])(
  "Thread switches immediately hide a valid %s sort key and preserve its value",
  async (kind) => {
    await i18n.changeLanguage("en");
    await render(<Editor editable start={{ document: { blocks: initial.document.blocks } }} />);
    const order = page.getByLabelText(
      kind === "firing" ? "Firing Alert order" : "Resolved Alert order",
      { exact: true },
    );
    const input = page.getByLabelText("Sort " + kind + " Alerts by label", { exact: true });
    await order.selectOptions("label");
    await input.fill("zone");
    await order.selectOptions("identifier");
    await expect.element(input).not.toBeInTheDocument();
    await order.selectOptions("label");
    await expect.element(input).toHaveValue("zone");
    if (kind === "resolved") {
      const resolved = page.getByLabelText("Include resolved Alerts", { exact: true });
      await resolved.selectOptions("no");
      await expect.element(input).not.toBeInTheDocument();
      await resolved.selectOptions("yes");
      await expect.element(input).toHaveValue("zone");
    }
    const rows = page.getByLabelText("Show Alert rows in replies", { exact: true });
    await rows.selectOptions("no");
    await expect.element(input).not.toBeInTheDocument();
    await rows.selectOptions("yes");
    await expect.element(input).toHaveValue("zone");
  },
);

test("Thread pins remain separate from Alerts and Links, and drop only on reset", async () => {
  await i18n.changeLanguage("en");
  await render(<Editor editable />);
  await expect.element(page.getByLabelText("Show Alert rows in replies")).toHaveValue("yes");
  await expect.element(page.getByLabelText("Alert limit")).toHaveValue(7);
  await button("Pin Alert limit").click();
  await page.getByLabelText("Show links in the Thread").selectOptions("no");
  await page.getByLabelText("Link placement").selectOptions("label");
  await expect.element(page.getByRole("status")).toHaveTextContent(
    JSON.stringify({
      thread: { limit: 7, links_enabled: false, placement: "label" },
    }),
  );
  await expect.element(page.getByLabelText("Link rules")).not.toBeInTheDocument();
  await button("Reset Link placement").click();
  await expect.element(page.getByLabelText("Link placement")).toHaveValue("shared");
  await expect.element(page.getByLabelText("Show links in the Thread")).toHaveValue("no");
  await page.getByLabelText("Link placement").selectOptions("beside_alert");
  await button("Inherit all Thread settings").click();
  await expect.element(page.getByRole("status")).toHaveTextContent("{}");
  await expect.element(page.getByLabelText("Include resolved Alerts")).toHaveValue("no");
  await expect.element(page.getByLabelText("Show links in the Thread")).toHaveValue("yes");
});

test("readers can inspect Thread settings without mutation controls or rule IDs", async () => {
  await i18n.changeLanguage("ru");
  await render(<Editor editable={false} />);
  const panel = page.getByTestId("thread-settings");
  await expect.element(panel).toMatchTextContent("Тред");
  await expect.element(panel).not.toMatchTextContent("KR000000000088");
  await expect.element(panel.getByRole("button")).not.toBeInTheDocument();
  await expect.element(panel.getByRole("combobox")).not.toBeInTheDocument();
});
