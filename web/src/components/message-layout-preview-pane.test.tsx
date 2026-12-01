// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Preview on real Alert Groups" of the message layout editor in a real browser, against a stubbed API (C-38.FR-10 to
// FR-12, FR-17, AC-7, AC-8, AC-10): the first offered Alert Group rendered from the unsaved draft in the Mattermost tab;
// the four tabs, each drawn as its messenger draws it with its buttons and length line; each edit of the draft rendered
// a short while after it, the request it replaced cancelled, nothing saved; the language and "Buttons as in" change the
// render and a Bridge Destination's limit shows in the Bridge tab; "Show the payload"; "Shortened: …" in the order of
// the cut; an Alert Group refused as past retention offered no more; the example on a Route with no Alert Group; a
// Route's template drawn as its body; "Send test message" with the draft; without templates:preview the pane says so
// and asks nothing — in English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type {
  AlertGroup,
  DestinationRef,
  Permission,
  Route,
  TemplatePreviewRequest,
  TemplatePreviewResult,
} from "../api/gen/model";
import i18n from "../i18n";
import {
  LAYOUT_ROUTE_ID,
  type PreviewMarkup,
  layoutRoute,
  messageLayout,
  openGroups,
  previewCut,
  previewResult,
  resolvedGroups,
} from "../test/fixtures/message-layout";
import { OLGA, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { MessageLayoutPreviewPane } from "./message-layout-preview-pane";

const MM = "DS0000000000MM";
const TG = "DS0000000000TG";
const BR = "DS0000000000BR";

const DESTINATIONS: DestinationRef[] = [
  { id: MM, name: "infra-notice", type: "mattermost", health: { state: "healthy" } },
  { id: TG, name: "infra-telegram", type: "telegram", health: { state: "healthy" } },
  { id: BR, name: "example-bridge", type: "bridge", health: { state: "healthy" } },
  { id: "DS0000000000WH", name: "chat-webhook", type: "webhook", health: { state: "healthy" } },
];

/** The labels of the options of a select. */
const optionLabels = (label: string) =>
  Array.from(page.getByLabelText(label).element().querySelectorAll("option"), (o) => o.textContent);

interface Preview {
  body: TemplatePreviewRequest;
  signal: AbortSignal | null | undefined;
  done: boolean;
}

interface Server {
  open: AlertGroup[];
  resolved: AlertGroup[];
  previews: Preview[];
  /** How long the next preview waits before it answers, in milliseconds. */
  delays: number[];
  /** The Alert Groups the preview refuses as past retention. */
  gone: Set<string>;
  /** Every other call: the pane saves nothing. */
  others: { method: string; url: string; body: unknown }[];
}

let server: Server;

const TITLES: Record<string, [number, string]> = {
  AG000000001290: [1290, "NodeDiskPressure"],
  AG000000001287: [1287, "KubernetesContainerOOMKilled"],
};

/** What the stubbed server renders for a preview: the draft's order, the language, the set and the cut. */
function rendered(req: TemplatePreviewRequest): TemplatePreviewResult {
  const markup: PreviewMarkup =
    req.format === "mrkdwn" || req.format === "html" || req.format === "commonmark"
      ? req.format
      : "markdown";
  const id = req.alert_group_id ?? "";
  const [number, title] = TITLES[id] ?? [1, "Example alert"];
  const result = previewResult(markup, {
    sample:
      req.alert_group_id === null || req.alert_group_id === undefined ? "example" : "alert_group",
    layout:
      req.template !== ""
        ? null
        : messageLayout({
            number,
            title,
            order: req.message_layout?.order,
            status: { key: "firing", word: req.language === "ru" ? "Горит" : "Firing" },
          }),
    output: req.template !== "" ? `Custom **body** of #${number}` : `#${number} ${title}`,
  });
  if (markup === "commonmark" && req.destination_id === BR) {
    result.messenger_limit = 1000;
  }
  if (markup === "markdown" && req.destination_id === TG) {
    result.payload = { mattermost_attachment: { actions: [{ name: "Acknowledge" }] } };
  }
  // Twelve Alerts and a long description: the description goes first, or the Alert list when it is hidden.
  if (id === "AG000000001290" && markup === "html") {
    result.length = 5210;
    result.cut =
      req.message_layout?.show_description === false
        ? previewCut({ blocks: ["alerts"], alerts: 4 })
        : previewCut({ blocks: ["description", "alerts"], description: true, alerts: 4 });
  }
  return result;
}

function answerPreview(preview: Preview, delay: number): Promise<Response> {
  return new Promise((resolve, reject) => {
    const answer = () => {
      preview.done = true;
      const id = preview.body.alert_group_id ?? "";
      resolve(
        server.gone.has(id)
          ? reply(
              422,
              problem(422, { errors: [{ pointer: "/alert_group_id", code: "unknown_id" }] }),
            )
          : reply(200, rendered(preview.body)),
      );
    };
    if (delay === 0) {
      answer();
      return;
    }
    const timer = setTimeout(answer, delay);
    preview.signal?.addEventListener("abort", () => {
      clearTimeout(timer);
      reject(new DOMException("The request was cancelled.", "AbortError"));
    });
  });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  server = {
    open: openGroups(),
    resolved: resolvedGroups(),
    previews: [],
    delays: [],
    gone: new Set(),
    others: [],
  };
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    const raw = init?.body;
    const body: unknown = typeof raw === "string" ? JSON.parse(raw) : null;
    if (url.pathname === "/api/v1/organization") {
      return Promise.resolve(reply(200, { retention: { alert_details_days: 90 } }));
    }
    if (url.pathname === "/api/v1/alert-groups") {
      const items = url.searchParams.getAll("status").includes("resolved")
        ? server.resolved
        : server.open;
      return Promise.resolve(reply(200, { items, next_cursor: null }));
    }
    if (url.pathname === "/api/v1/template-previews") {
      const preview: Preview = {
        // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the request the pane sent
        body: body as TemplatePreviewRequest,
        signal: init?.signal,
        done: false,
      };
      server.previews.push(preview);
      return answerPreview(preview, server.delays.shift() ?? 0);
    }
    server.others.push({ method: init?.method ?? "GET", url: url.pathname, body });
    if (url.pathname.endsWith("/tests")) {
      return Promise.resolve(
        reply(200, {
          steps: [{ name: "message", duration_ms: 90, error_class: "none" }],
          health: { state: "healthy" },
          request_log_run: "CR0000000000AA",
        }),
      );
    }
    return Promise.resolve(reply(404, problem(404)));
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

function Harness({ route, template }: { route: Route; template: string }) {
  const [layout, setLayout] = useState(route.message_layout);
  return (
    <>
      <button
        type="button"
        onClick={() => setLayout((l) => ({ ...l, order: ["alerts", "fields", "text", "labels"] }))}
      >
        Move the Alert list up
      </button>
      <button type="button" onClick={() => setLayout((l) => ({ ...l, show_description: false }))}>
        Hide the description
      </button>
      <button type="button" onClick={() => setLayout((l) => ({ ...l, alerts_listed: Number.NaN }))}>
        Type a number not in full
      </button>
      <MessageLayoutPreviewPane
        route={route}
        layout={layout}
        template={template}
        labelsUnsaved={false}
      />
    </>
  );
}

async function renderPane({
  permissions = ["routes:read", "routes:write", "templates:preview", "destinations:test"],
  template = "",
  route = layoutRoute({ destinations: DESTINATIONS }),
}: { permissions?: Permission[]; template?: string; route?: Route } = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, OLGA, "admin", permissions);
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Harness route={route} template={template} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const last = () => server.previews.at(-1)?.body;
const tab = (name: string) => page.getByRole("tab", { name, exact: true });
const panel = () => page.getByRole("tabpanel");
const buttons = () =>
  page
    .getByTestId("layout-button")
    .elements()
    .map((b) => b.textContent);
const group = () => page.getByRole("combobox", { name: "Preview on real Alert Groups" });

describe("the preview pane", () => {
  test("renders the first offered Alert Group from the unsaved draft in the Mattermost tab", async () => {
    await renderPane();
    await expect
      .element(page.getByRole("heading", { name: "Preview on real Alert Groups" }))
      .toBeVisible();
    await expect.element(tab("Mattermost")).toHaveAttribute("aria-selected", "true");
    await expect
      .element(panel().getByTestId("layout-title"))
      .toMatchTextContent("#1290 NodeDiskPressure (opens in a new tab) — Firing");
    expect(last()).toEqual({
      kind: "root_message",
      template: "",
      format: "markdown",
      route_id: LAYOUT_ROUTE_ID,
      language: "en",
      alert_group_id: "AG000000001290",
      message_layout: layoutRoute().message_layout,
      destination_id: null,
    });
    expect(buttons()).toEqual(["Acknowledge", "Resolve", "Snooze 1h"]);
    await expect
      .element(page.getByTestId("layout-length"))
      .toHaveTextContent("Length: 812 / 16,383 (Mattermost)");
    // Screen readers hear one short line, not the message and its payload.
    const live = panel().element().querySelectorAll('[aria-live], [role="status"], [role="alert"]');
    expect(Array.from(live, (e) => e.getAttribute("data-testid"))).toEqual([
      "layout-preview-status",
    ]);
    await expect
      .element(page.getByTestId("layout-preview-status"))
      .toHaveTextContent("Length: 812 / 16,383 (Mattermost)");
    // An outgoing webhook carries no messenger's buttons and ignores the layout: neither list offers it.
    expect(optionLabels("Buttons as in")).toEqual([
      "The Organization's set",
      "infra-notice",
      "infra-telegram",
      "example-bridge",
    ]);
    expect(optionLabels("Destination")).toEqual([
      "infra-notice",
      "infra-telegram",
      "example-bridge",
    ]);
    // The other Alert Group of the picker.
    await userEvent.selectOptions(group(), "AG000000001287");
    await expect
      .element(panel().getByTestId("layout-title"))
      .toMatchTextContent("#1287 KubernetesContainerOOMKilled (opens in a new tab) — Firing");
    expect(last()?.alert_group_id).toBe("AG000000001287");
  });

  test("draws each of the four tabs as its messenger does, with its length line", async () => {
    await renderPane();
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    await tab("Slack").click();
    await expect.element(panel().getByTestId("layout-slack")).toBeVisible();
    await expect
      .element(page.getByTestId("layout-blocks-count"))
      .toHaveTextContent("Blocks: 9 / 50 (Slack)");
    await expect
      .element(page.getByTestId("layout-length"))
      .toHaveTextContent("Length: 412 / 3,000 (Slack)");
    expect(last()?.format).toBe("mrkdwn");
    // Slack folds the Snooze buttons into one menu, which the tab shows with them.
    expect(buttons()).toEqual(["Acknowledge", "Resolve", "Snooze ▾"]);
    await tab("Telegram").click();
    await expect.element(panel().getByTestId("layout-telegram")).toBeVisible();
    await expect
      .element(page.getByTestId("layout-length"))
      .toHaveTextContent("Length: 5,210 / 4,096 (Telegram)");
    expect(
      page
        .getByTestId("layout-button-row")
        .elements()
        .map((r) => r.textContent),
    ).toEqual(["AcknowledgeResolve", "Snooze 1h"]);
    await tab("Bridge").click();
    await expect.element(panel().getByTestId("layout-json")).toMatchTextContent('"number": 1290');
    expect(buttons()).toEqual(["Acknowledge", "Resolve", "Snooze 1h"]);
    await expect
      .element(page.getByTestId("layout-length"))
      .toHaveTextContent("Length: 812 (Bridge), no limit");
    // A tab rendered before comes back at once.
    const count = server.previews.length;
    await tab("Mattermost").click();
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    expect(server.previews.length).toBe(count);
  });

  test("follows each edit of the draft without saving, and cancels the request a newer draft replaced", async () => {
    server.delays = [1500];
    await renderPane();
    await expect.poll(() => server.previews.length).toBe(1);
    const first = server.previews[0];
    await page.getByRole("button", { name: "Move the Alert list up" }).click();
    await expect
      .poll(() => last()?.message_layout?.order, { timeout: 3000 })
      .toEqual(["alerts", "fields", "text", "labels"]);
    expect(first?.signal?.aborted).toBe(true);
    expect(first?.done).toBe(false);
    // The Alert list is drawn above the key labels, as the draft orders it.
    await vi.waitFor(() => {
      const card = page.getByTestId("layout-mattermost").element();
      const alerts = card.querySelector('[data-testid="layout-alerts"]');
      const labels = card.querySelector('[data-testid="layout-labels"]');
      expect(alerts !== null && labels !== null).toBe(true);
      expect(
        (alerts?.compareDocumentPosition(labels ?? alerts) ?? 0) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });
    // A number not typed in full keeps the last layout that renders.
    const count = server.previews.length;
    await page.getByRole("button", { name: "Type a number not in full" }).click();
    await new Promise((r) => setTimeout(r, 700));
    expect(server.previews.length).toBe(count);
    // Nothing is saved: the only calls are the reads and the previews.
    expect(server.others).toEqual([]);
  });

  test("the language and the buttons of a Destination change the render", async () => {
    await renderPane();
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    await userEvent.selectOptions(page.getByLabelText("Language"), "ru");
    await expect
      .element(panel().getByTestId("layout-title"))
      .toMatchTextContent("#1290 NodeDiskPressure (opens in a new tab) — Горит");
    expect(last()?.language).toBe("ru");
    await userEvent.selectOptions(page.getByLabelText("Buttons as in"), TG);
    await expect.poll(buttons).toEqual(["Acknowledge"]);
    expect(last()?.destination_id).toBe(TG);
    await userEvent.selectOptions(page.getByLabelText("Buttons as in"), "The Organization's set");
    await expect.poll(buttons).toEqual(["Acknowledge", "Resolve", "Snooze 1h"]);
    // The Organization's set rendered before comes back from the cache, without a request.
    // A Bridge Destination's max_body_length is the Bridge tab's limit.
    await userEvent.selectOptions(page.getByLabelText("Buttons as in"), BR);
    await tab("Bridge").click();
    await expect
      .element(page.getByTestId("layout-length"))
      .toHaveTextContent("Length: 812 / 1,000 (Bridge)");
  });

  test("says what shortening cut, the description first, and the Alert list first with it hidden", async () => {
    await renderPane();
    await tab("Telegram").click();
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Shortened: the description and 4 Alerts are cut");
    // What was cut is the line screen readers hear.
    await expect
      .element(page.getByTestId("layout-preview-status"))
      .toHaveTextContent("Shortened: the description and 4 Alerts are cut");
    // The drawn message lacks what was cut.
    expect(panel().getByTestId("layout-alerts").elements()).toHaveLength(0);
    await page.getByRole("button", { name: "Hide the description" }).click();
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Shortened: 4 Alerts are cut");
  });

  test("shows the exact payload of the tab", async () => {
    await renderPane();
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    await page.getByRole("button", { name: "Show the payload" }).click();
    const box = page.getByRole("region", { name: "The payload Mattermost receives" });
    await expect.element(box).toBeVisible();
    expect(JSON.parse(box.element().textContent ?? "")).toEqual(
      previewResult("markdown").payload?.mattermost_attachment,
    );
    await tab("Telegram").click();
    await expect
      .element(page.getByRole("region", { name: "The payload Telegram receives" }))
      .toMatchTextContent("<b>#1287 KubernetesContainerOOMKilled</b>");
  });

  test("an Alert Group refused as past retention is offered no more, and the next is shown", async () => {
    server.gone.add("AG000000001290");
    await renderPane();
    await expect
      .element(panel().getByTestId("layout-title"))
      .toMatchTextContent("#1287 KubernetesContainerOOMKilled (opens in a new tab) — Firing");
    expect(Array.from(group().element().querySelectorAll("option"), (o) => o.value)).toEqual([
      "AG000000001287",
      "AG000000001201",
    ]);
  });

  test("a Route with no Alert Group renders the example, marked Example", async () => {
    server.open = [];
    server.resolved = [];
    await renderPane();
    await expect.element(page.getByTestId("layout-preview-example")).toHaveTextContent("Example");
    await expect.element(group()).toHaveValue("example");
    expect(last()?.alert_group_id).toBeNull();
  });

  test("a Route with a Root message template has no layout: the tab shows the template's body", async () => {
    await renderPane({ template: "Custom **body**" });
    await expect
      .element(panel().getByTestId("layout-template-body"))
      .toHaveTextContent("Custom body of #1290");
    expect(last()?.template).toBe("Custom **body**");
    await tab("Bridge").click();
    await expect.element(page.getByTestId("layout-bridge-none")).toBeVisible();
  });

  test("sends the draft and the shown Alert Group as a test message", async () => {
    await renderPane();
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    await page.getByRole("button", { name: "Move the Alert list up" }).click();
    await page.getByRole("button", { name: "Send test message" }).click();
    await expect
      .element(page.getByTestId("layout-test-sent"))
      .toHaveTextContent("Sent to infra-notice");
    expect(server.others).toEqual([
      {
        method: "POST",
        url: `/api/v1/destinations/${MM}/tests`,
        body: {
          source: { kind: "alert_group", alert_group_id: "AG000000001290" },
          message_layout: {
            ...layoutRoute().message_layout,
            order: ["alerts", "fields", "text", "labels"],
          },
          route_id: LAYOUT_ROUTE_ID,
        },
      },
    ]);
  });

  test("without templates:preview the pane says so and asks nothing", async () => {
    await renderPane({ permissions: ["routes:read", "routes:write"] });
    await expect
      .element(page.getByTestId("layout-preview-denied"))
      .toHaveTextContent("The preview needs the Permission to preview templates.");
    await new Promise((r) => setTimeout(r, 300));
    expect(server.previews).toHaveLength(0);
    expect(page.getByRole("button", { name: "Send test message" }).elements()).toHaveLength(0);
  });

  test("a Responder without destinations:test sees the preview but no test message", async () => {
    await renderPane({ permissions: ["routes:read", "templates:preview"] });
    await expect.element(panel().getByTestId("layout-mattermost")).toBeVisible();
    expect(page.getByTestId("layout-test-message").elements()).toHaveLength(0);
  });

  test("at 360 px nothing scrolls sideways, and the payload scrolls inside its box", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seedSession(queryClient, OLGA, "admin", [
      "routes:read",
      "templates:preview",
      "destinations:test",
    ]);
    await render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={queryClient}>
          <div style={{ width: 360 }} data-testid="phone">
            <Harness route={layoutRoute({ destinations: DESTINATIONS })} template="" />
          </div>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    await tab("Slack").click();
    await expect.element(panel().getByTestId("layout-slack")).toBeVisible();
    await page.getByRole("button", { name: "Show the payload" }).click();
    await expect.element(page.getByTestId("layout-payload")).toBeVisible();
    const phone = page.getByTestId("phone").element();
    expect(phone.scrollWidth).toBeLessThanOrEqual(360);
    const box = page.getByTestId("layout-payload").element();
    expect(box.getBoundingClientRect().width).toBeLessThanOrEqual(360);
  });

  test("in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderPane();
    await expect
      .element(page.getByRole("heading", { name: "Превью на реальных группах алертов" }))
      .toBeVisible();
    await expect.element(page.getByLabelText("Кнопки как в")).toBeVisible();
    await expect
      .element(page.getByLabelText("Кнопки как в"))
      .toMatchTextContent("Набор организации");
    await expect
      .element(page.getByTestId("layout-length"))
      .toMatchTextContent(/^Длина: 812 \/ 16\s383 \(Mattermost\)$/u);
    await tab("Telegram").click();
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Сокращено: отрезано описание и 4 алерта");
    await expect.element(page.getByRole("button", { name: "Показать содержимое" })).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Отправить тестовое сообщение" }))
      .toBeVisible();
    // The Route's language is the message's, whatever the language of the page.
    expect(last()?.language).toBe("en");
  });
});
