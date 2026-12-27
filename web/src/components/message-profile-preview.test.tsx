// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import {
  alerts,
  commonLabels,
  operations,
  profilePreview,
} from "../test/fixtures/message-profiles";
import { reply } from "../test/fixtures/schedules";
import { MessageProfilePreview, useProfilePreview } from "./message-profile-preview";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(() => {
  vi.restoreAllMocks();
});

test.each([
  { format: "markdown", basis: "sections" },
  { format: "html", basis: "payload" },
  { format: "mrkdwn", basis: "payload" },
  { format: "commonmark", basis: "bridge_floor" },
  { format: "commonmark", basis: "bridge_cached" },
  { format: "commonmark", basis: "payload" },
] as const)(
  "$format with $basis renders the Ack Timeout notice and its Runbook exactly once",
  async ({ format, basis }) => {
    const href = "https://example.org/runbook";
    const notice = "Timeout";
    const link = {
      markdown: "[Runbook](" + href + ")",
      commonmark: "[Runbook](" + href + ")",
      mrkdwn: "<" + href + "|Runbook>",
      html: '<a href="' + href + '">Runbook</a>',
    }[format];
    const id = "MB000000000081";
    const result = profilePreview(basis === "payload" ? notice + "\n" + link : notice);
    result.budget.basis = basis;
    result.format = format;
    result.thread_event = { kind: "ack_timeout", degraded: false, notice };
    result.sections = [
      {
        id,
        status: "rendered",
        output: link,
        links: {
          placement: "shared",
          items: [{ kind: "runbook", block_id: id, name: "Runbook", href, inline: false }],
        },
      },
    ];
    await render(<MessageProfilePreview result={result} selected={id} onSelect={vi.fn()} />);
    const replyText = page.getByTestId("thread-output");
    expect(replyText.element().textContent).toBe("Timeout\nRunbook");
    await expect.element(replyText.getByRole("link")).not.toBeInTheDocument();
  },
);

test.each([
  { url: "https://muster.example/alert-groups/42", live: true, linked: true },
  { url: "https://example.org/alert-groups/1", live: false, linked: false },
  { url: "javascript:void(0)", live: true, linked: false },
  { url: "", live: true, linked: false },
])("real heading link and selection are independent for $url", async ({ url, live, linked }) => {
  const result = profilePreview("🔴 #42 RabbitMQ");
  result.sample = live ? "alert_group" : "example";
  const section = result.sections[0];
  if (!section) throw new Error("Missing Heading");
  section.heading = {
    text: "#42 RabbitMQ",
    url,
    emoji: "🔴",
    color: "#cc0000",
    show_number: true,
    show_title: true,
    status: "firing",
    status_word: "Firing",
  };
  const select = vi.fn();
  await render(<MessageProfilePreview result={result} selected={commonLabels} onSelect={select} />);
  const heading = page.getByRole("button", { name: "Heading" });
  await heading.click();
  expect(select).toHaveBeenCalledWith(section.id);
  const link = page.getByRole("link");
  if (linked) {
    await expect.element(link).toHaveAttribute("href", url);
    await expect.element(link).toHaveTextContent(section.heading.text);
    await expect.element(heading).toHaveTextContent("🔴");
  } else {
    await expect.element(link).not.toBeInTheDocument();
    await expect.element(heading).toHaveTextContent("🔴 #42 RabbitMQ");
  }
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

test.each(["markdown", "commonmark", "mrkdwn"] as const)(
  "%s keeps multiline Summary and Description values bold and strikes each resolved line",
  async (format) => {
    const bold = format === "mrkdwn" ? "*" : "**";
    const strike = format === "mrkdwn" ? "~" : "~~";
    const firing = bold + "Disk full\nCheck volume" + bold;
    const resolved = strike + "Space freed" + strike + "\n" + strike + "Volume OK" + strike;
    const settings = { bold: true, differences: "per_alert" };
    const summary = "MB000000000021";
    const description = "MB000000000022";
    const result = profilePreview("Storage", [
      { id: summary, kind: "summary", settings },
      { id: description, kind: "description", settings },
      { id: alerts, kind: "alerts", settings: { format: "b" } },
    ]);
    result.format = format;
    result.sections = [
      { id: summary, status: "rendered", output: firing + "\n" + resolved },
      { id: description, status: "rendered", output: resolved + "\n" + firing },
      { id: alerts, status: "rendered", output: firing, firing_count: 2 },
    ];
    await render(
      <I18nextProvider i18n={i18n}>
        <MessageProfilePreview result={result} selected={summary} onSelect={vi.fn()} />
      </I18nextProvider>,
    );
    for (const name of ["Summary", "Description"]) {
      const content = page.getByRole("button", { name }).element();
      expect(content.textContent).toBe(
        name === "Summary"
          ? "Disk full\nCheck volume\nSpace freed\nVolume OK"
          : "Space freed\nVolume OK\nDisk full\nCheck volume",
      );
      expect(content.querySelectorAll("strong")).toHaveLength(1);
      expect(content.querySelector("strong")?.textContent).toBe("Disk full\nCheck volume");
      expect(Array.from(content.querySelectorAll("s"), (line) => line.textContent)).toEqual([
        "Space freed",
        "Volume OK",
      ]);
    }
    // The same text in two independent Alert lines has two unpaired markers.
    const lines = page.getByRole("button", { name: "Alerts" }).element();
    expect(lines.textContent).toBe(firing);
    expect(lines.querySelector("strong")).toBeNull();
  },
);

test.each([
  { format: "markdown", output: "*текст* \\*literal\\* **bold**", literal: "*literal*" },
  { format: "commonmark", output: "*текст* \\*literal\\* **bold**", literal: "*literal*" },
  { format: "mrkdwn", output: "_текст_ _\u200bliteral_\u200b *bold*", literal: "_literal_" },
] as const)(
  "Custom text in $format shows italic and escaped markers",
  async ({ format, output, literal }) => {
    const id = "MB000000000023";
    const result = profilePreview("Template", [
      { id, kind: "custom_text", settings: { format, template: output } },
    ]);
    result.format = format;
    result.sections = [{ id, status: "rendered", output }];
    await render(
      <I18nextProvider i18n={i18n}>
        <MessageProfilePreview result={result} selected={id} onSelect={vi.fn()} />
      </I18nextProvider>,
    );
    const content = page.getByRole("button", { name: "Custom text" }).element();
    expect(content.textContent).toBe("текст " + literal + " bold");
    expect(content.querySelectorAll("em")).toHaveLength(1);
    expect(content.querySelector("em")?.textContent).toBe("текст");
    expect(content.querySelector("strong")?.textContent).toBe("bold");
  },
);

async function alertRows(format: ReturnType<typeof profilePreview>["format"], output: string) {
  const result = profilePreview();
  result.format = format;
  result.sections = [
    { id: alerts, status: "rendered", output, firing_count: 1, resolved_count: 1 },
  ];
  await render(
    <I18nextProvider i18n={i18n}>
      <MessageProfilePreview result={result} selected={alerts} onSelect={vi.fn()} />
    </I18nextProvider>,
  );
  return page.getByRole("button", { name: "Alerts" }).element();
}

test.each([
  { language: "en", name: "Custom text" },
  { language: "ru", name: "Произвольный текст" },
])("Custom text buttons describe each occurrence in $language", async ({ language, name }) => {
  await i18n.changeLanguage(language);
  const texts = ["MPBase", "MPChannel", "MPLocal", "MPFinish"];
  const blocks = texts.map((text, index) => ({
    id: "MB00000000000" + index,
    kind: "custom_text",
    settings: { text },
  }));
  const result = profilePreview("Custom", blocks);
  result.sections = blocks.map(({ id, settings }) => ({
    id,
    status: "rendered",
    output: "**" + settings.text + "**",
  }));
  const select = vi.fn();
  await render(
    <I18nextProvider i18n={i18n}>
      <MessageProfilePreview result={result} selected="" onSelect={select} />
    </I18nextProvider>,
  );
  const buttons = page.getByRole("button", { name, exact: true });
  for (const [index, block] of blocks.entries()) {
    await expect.element(buttons.nth(index)).toHaveAccessibleDescription(block.settings.text);
    await buttons.nth(index).click();
    expect(select).toHaveBeenLastCalledWith(block.id);
  }
});

const quote = (text: string) =>
  '<blockquote expandable><b><a href="https://example.org/?a=1&amp;b=2">' +
  text +
  "</a></b></blockquote>";

test("Telegram quotes retain bold text and separate strikes without live links", async () => {
  const rows = [
    quote("worker\nsecond"),
    "<s>" + quote("finished") + "</s>",
    "<s>" + quote("second") + "</s>",
  ];
  const content = await alertRows("html", rows.join("\n"));
  expect(content.textContent).toBe("worker\nsecond\nfinished\nsecond");
  expect(content.querySelectorAll('[role="blockquote"] strong')).toHaveLength(3);
  expect(Array.from(content.querySelectorAll("s"), (row) => row.textContent)).toEqual([
    "finished",
    "second",
  ]);
  expect(content.querySelector("a, [href], details, button")).toBeNull();
});

test.each(["markdown", "commonmark"] as const)(
  "%s distinguishes underscore emphasis from identifiers and escapes",
  async (format) => {
    const content = await alertRows(format, "_текст_ pod_name node_id \\_literal\\_ _pod_name_");
    expect(content.textContent).toBe("текст pod_name node_id _literal_ pod_name");
    expect(Array.from(content.querySelectorAll("em"), (item) => item.textContent)).toEqual([
      "текст",
      "pod_name",
    ]);
  },
);

test("Slack keeps literal stars in both rows and strikes only the resolved row", async () => {
  const content = await alertRows("mrkdwn", "2*3\n~2*3~");
  expect(content.textContent).toBe("2*3\n2*3");
  expect(content.querySelector("strong")).toBeNull();
  expect(content.querySelectorAll("s")).toHaveLength(1);
  expect(content.querySelector("s")?.textContent).toBe("2*3");
  expect(content.querySelector("s:last-child")).toBe(content.querySelector("s"));
});

test.each(["markdown", "commonmark"] as const)(
  "%s keeps unmatched markers on their row and renders paired markers inside a strike",
  async (format) => {
    const content = await alertRows(format, "2**3\n~~**done** 2**3~~");
    expect(content.textContent).toBe("2**3\ndone 2**3");
    expect(content.querySelectorAll("s")).toHaveLength(1);
    expect(content.querySelector("s")?.textContent).toBe("done 2**3");
    expect(content.querySelectorAll("strong")).toHaveLength(1);
    expect(content.querySelector("s > strong")?.textContent).toBe("done");
  },
);

test.each(["markdown", "commonmark"] as const)(
  "%s preserves paths and removes only punctuation escapes",
  async (format) => {
    const content = await alertRows(format, "C:\\logs\\prod\n~~pod\\_name C:\\\\logs\\\\prod~~");
    expect(content.textContent).toBe("C:\\logs\\prod\npod_name C:\\logs\\prod");
    expect(content.querySelector("s")?.textContent).toBe("pod_name C:\\logs\\prod");
  },
);

test.each([
  {
    format: "markdown",
    value: 'pod\\_name: "Bob\'s" & \\<img\\>',
    start: "~~",
    end: "~~",
    link: "[More](https://example.org)",
  },
  {
    format: "commonmark",
    value: 'pod\\_name: "Bob\'s" \\& \\<img\\>',
    start: "~~",
    end: "~~",
    link: "[More](https://example.org)",
  },
  {
    format: "html",
    value: "pod_name: &#34;Bob&#39;s&#34; &amp; &lt;img&gt;",
    start: "<s>",
    end: "</s>",
    link: '<a href="https://example.org">More</a>',
  },
  {
    format: "mrkdwn",
    value: 'pod_\u200bname: "Bob\'s" &amp; &lt;img&gt;',
    start: "~",
    end: "~",
    link: "<https://example.org|More>",
  },
] as const)(
  "mixed Alert rows in $format preserve punctuation and strike only the resolved row",
  async ({ format, value, start, end, link }) => {
    const output = "One " + value + "\n" + start + "Two " + value + end + "\n" + link;
    const content = await alertRows(format, output);
    const label = 'pod_name: "Bob\'s" & <img>';
    expect(content.textContent).toBe("One " + label + "\nTwo " + label + "\nMore");
    expect(content.querySelectorAll("s")).toHaveLength(1);
    expect(content.querySelector("s")?.textContent).toBe("Two " + label);
    expect(content.querySelector("a, img")).toBeNull();
  },
);

function exported(message: string) {
  const result = profilePreview(message);
  result.state = {
    status: "firing",
    language: "en",
    started_at: "2026-10-12T09:00:00Z",
    firing_count: 1,
    resolved_count: 0,
  };
  result.technical = { assumed_limits: false, payload: { message } };
  return result;
}

function ChangingSource() {
  const [active, setActive] = useState(true);
  const { result, error } = useProfilePreview(
    {
      document: operations.document,
      channel: "mattermost",
      source: { example: active ? "mixed_statuses" : "long_content" },
    },
    true,
  );
  return (
    <>
      <button type="button" onClick={() => setActive((a) => !a)}>
        switch
      </button>
      <p data-testid="current-preview">{error ? "failed" : result?.output}</p>
      {result && <MessageProfilePreview result={result} selected="" onSelect={vi.fn()} />}
    </>
  );
}

test.each([200, 412, 501])(
  "A to B to A ignores the first A even after late HTTP %i",
  async (status) => {
    let finish!: (response: Response) => void;
    const late = new Promise<Response>((done) => {
      finish = done;
    });
    const fetch = vi
      .spyOn(window, "fetch")
      .mockImplementationOnce(() => late)
      .mockImplementation(async (_input, init) => {
        const second = typeof init?.body === "string" && init.body.includes("long_content");
        return reply(200, exported(second ? "B" : "fresh A"));
      });
    const client = new QueryClient();
    await render(
      <QueryClientProvider client={client}>
        <ChangingSource />
      </QueryClientProvider>,
    );
    await expect.poll(() => fetch.mock.calls.length).toBe(1);
    const change = page.getByRole("button", { name: "switch" });
    await change.click();
    const current = page.getByTestId("current-preview");
    const payload = page.getByTestId("show-payload");
    const text = page.getByTestId("technical-text");
    await expect.element(current).toHaveTextContent("B");
    await payload.click();
    await expect.element(text).toMatchTextContent('"message": "B"');
    await change.click();
    await expect.element(page.getByTestId("download-payload")).not.toBeInTheDocument();
    await expect.element(current).toHaveTextContent("fresh A");
    await payload.click();
    expect(fetch.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    finish(
      reply(status, status === 200 ? exported("obsolete A") : { title: "Late refusal", status }),
    );
    await late;
    await expect.poll(() => client.isFetching()).toBe(0);
    await expect.element(current).toHaveTextContent("fresh A");
    await expect.element(text).toMatchTextContent('"message": "fresh A"');
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);
    await page.getByTestId("copy-payload").click();
    expect(write).toHaveBeenCalledWith(JSON.stringify({ message: "fresh A" }, null, 2));
    expect(fetch).toHaveBeenCalledTimes(3);
  },
);

test("the collapsed root leaves the reply, separate budgets and removal reasons available", async () => {
  const result = profilePreview("Root heading");
  result.state = {
    status: "firing",
    language: "en",
    started_at: "2026-10-12T09:00:00Z",
    example: "mixed_statuses",
    firing_count: 2,
    resolved_count: 1,
  };
  result.technical = { assumed_limits: true, payload: { message: "root only" } };
  result.diagnostics.push({ block_id: commonLabels, stage: "optional", reason: "block_removed" });
  result.reply = {
    output: "Reminder [Address](https://example.org)",
    thread_event: { kind: "reminder", degraded: false, notice: "Reminder" },
    budget: { ...result.budget, used: 33 },
    technical: { assumed_limits: true, payload: { message: "reply only", root_id: "preview" } },
    sections: [],
    diagnostics: [{ block_id: alerts, stage: "optional", reason: "alert_removed" }],
  };
  const select = vi.fn();
  function Display() {
    const [expanded, setExpanded] = useState(true);
    return (
      <MessageProfilePreview
        result={result}
        expanded={expanded}
        onExpand={setExpanded}
        selected={commonLabels}
        onSelect={select}
      />
    );
  }
  await render(
    <I18nextProvider i18n={i18n}>
      <Display />
    </I18nextProvider>,
  );
  const toggle = page.getByTestId("toggle-preview-root");
  const root = page.getByTestId("profile-preview");
  const thread = page.getByTestId("profile-reply");
  await expect.element(root).toMatchTextContent("12 of 100");
  await expect.element(root).toMatchTextContent("Block removed to fit the limit");
  await root.getByTestId("show-payload").click();
  await expect.element(root.getByTestId("technical-text")).toMatchTextContent("root only");
  await toggle.click();
  await expect.element(toggle).toHaveAttribute("aria-expanded", "false");
  await expect.element(root).not.toBeVisible();
  await expect.element(thread).toBeVisible();
  await expect.element(thread).toMatchTextContent("33 of 100");
  await expect.element(thread).toMatchTextContent("Assumed limits");
  await thread.getByTestId("show-payload").click();
  await expect.element(thread.getByTestId("technical-text")).toMatchTextContent("reply only");
  await expect.element(thread.getByTestId("technical-text")).not.toMatchTextContent("root only");
  await expect.element(thread.getByTestId("thread-output")).toMatchTextContent("Reminder");
  await expect.element(thread.getByRole("link")).not.toBeInTheDocument();
  await thread.getByRole("button", { name: /Alert removed to fit/ }).click();
  expect(select).toHaveBeenCalledWith(alerts);
  await toggle.click();
  await expect.element(root).toBeVisible();
});
