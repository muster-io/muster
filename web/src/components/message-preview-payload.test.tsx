// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { MessagePreviewPayload } from "./message-preview-payload";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(() => {
  vi.restoreAllMocks();
});

function downloads() {
  const names: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    names.push(this.download);
  });
  return names;
}

const examples = [
  {
    channel: "mattermost",
    format: "markdown",
    payload: {
      channel_id: "mm",
      props: { attachments: [{ text: "Queue", actions: [{ name: "Ack" }] }] },
    },
  },
  {
    channel: "telegram",
    format: "html",
    payload: { chat_id: -100, text: "<b>Queue</b>", parse_mode: "HTML" },
  },
  {
    channel: "slack",
    format: "mrkdwn",
    payload: {
      channel: "sl",
      text: "Queue",
      blocks: [{ type: "actions", elements: [{ type: "button", text: "Ack" }] }],
    },
  },
  {
    channel: "bridge",
    format: "commonmark",
    payload: {
      title: "Queue",
      body: "Body [Open](https://example.org/?token=[redacted]&view=1)",
      layout: {
        show_number: false,
        show_status_word: false,
        blocks: [
          { id: "a", kind: "custom_text", format: "plain", fallback: "Body", future: "retained" },
        ],
      },
    },
  },
] as const;

test.each(examples)(
  "$channel displays, copies and downloads the same adapter JSON",
  async ({ channel, format, payload }) => {
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);
    const url = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:example");
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => undefined);
    const names = downloads();
    await render(
      <MessagePreviewPayload
        format={format}
        reply={false}
        technical={{ assumed_limits: false, payload }}
      />,
    );
    await page.getByRole("button", { name: "Payload" }).click();
    const text = page.getByTestId("technical-text").element().textContent;
    expect(text).toBe(JSON.stringify(payload, null, 2));
    await page.getByRole("button", { name: "Copy JSON" }).click();
    expect(write).toHaveBeenCalledWith(text);
    await expect.element(page.getByText("JSON copied.")).toBeVisible();
    expect(url).not.toHaveBeenCalled();
    await page.getByRole("button", { name: "Download JSON" }).click();
    expect(names).toEqual(["muster-" + channel + "-root.json"]);
    const file = url.mock.calls[0]?.[0];
    if (!(file instanceof Blob)) throw new Error("Missing file");
    expect(file.type).toBe("application/json");
    expect(await file.text()).toBe(text);
    expect(revoke).toHaveBeenCalledWith("blob:example");
    if (format === "commonmark") {
      await page.getByRole("button", { name: "Body" }).click();
      expect(page.getByTestId("technical-text").element().textContent).toBe(
        examples[3].payload.body,
      );
      await page.getByRole("button", { name: "Layout" }).click();
      expect(page.getByTestId("technical-text").element().textContent).toBe(
        JSON.stringify(examples[3].payload.layout, null, 2),
      );
    } else {
      await expect.element(page.getByTestId("show-layout")).not.toBeInTheDocument();
    }
  },
);

test.each([
  { reason: "no_cached_info", text: "No cached Bridge capabilities" },
  { reason: "structured_blocks_unsupported", text: "does not support structured blocks" },
  { reason: "no_visible_blocks", text: "no visible body blocks" },
] as const)("Bridge explains $reason without inventing a Layout", async ({ reason, text }) => {
  const technical = {
    assumed_limits: reason === "no_cached_info",
    payload: { body: "Only body" },
    layout_unavailable_reason: reason,
  };
  await render(<MessagePreviewPayload format="commonmark" reply technical={technical} />);
  await page.getByTestId("show-layout").click();
  await expect.element(page.getByTestId("layout-reason")).toMatchTextContent(text);
  await expect.element(page.getByTestId("technical-text")).not.toBeInTheDocument();
  await page.getByTestId("show-visual").click();
  await expect.element(page.getByTestId("bridge-visual")).toMatchTextContent("Only body");
});

test("a denied clipboard leaves the reply download available", async () => {
  vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(
    new DOMException("Blocked", "NotAllowedError"),
  );
  const names = downloads();
  const technical = { assumed_limits: false, payload: { text: "Reply", thread_ts: "preview" } };
  await render(<MessagePreviewPayload format="mrkdwn" reply technical={technical} />);
  await page.getByTestId("show-payload").click();
  await page.getByTestId("copy-payload").click();
  await expect.element(page.getByText(/could not copy the JSON/)).toBeVisible();
  await page.getByTestId("download-payload").click();
  expect(names).toEqual(["muster-slack-reply.json"]);
});
