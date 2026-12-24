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
function Editor({ editable }: { editable: boolean }) {
  const [draft, setDraft] = useState<EditorDraft>(() => editorDraft(initial));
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
