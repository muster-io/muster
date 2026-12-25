// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Send test message" of the message layout editor in a real browser (C-16.FR-1, C-38.FR-17, AC-12): with a chosen
// Destination of the Route it calls testDestination with the unsaved layout, the Alert Group the preview shows (or the
// example) and the Route, and shows the steps and "Sent to {Destination}"; a failed step shows its class and no
// "Sent to"; a refusal says why; nothing else is called, so no Route is saved and no Root message edited; without
// destinations:test there is no button — in English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type {
  DestinationRef,
  DestinationTestRequest,
  DestinationTestResult,
  Permission,
} from "../api/gen/model";
import { TestDestinationBody } from "../api/gen/zod/destinations/destinations.zod";
import i18n from "../i18n";
import { LAYOUT_ROUTE_ID, routeMessageLayout } from "../test/fixtures/message-layout";
import { OLGA, problem, reply, seedSession } from "../test/fixtures/schedules";
import type { PreviewSource } from "./message-layout-group-picker";
import { MessageLayoutTestMessage, testMessageRequest } from "./message-layout-test-message";

const DESTINATIONS: DestinationRef[] = [
  {
    id: "DS0000000000MM",
    name: "infra-notice",
    type: "mattermost",
    health: { state: "healthy" },
  },
  { id: "DS0000000000TG", name: "infra-telegram", type: "telegram", health: { state: "healthy" } },
];

const LAYOUT = routeMessageLayout({ order: ["alerts", "fields", "text", "labels"] });

test("the generated request schema requires exactly one source or profile draft", () => {
  const legacy = { source: { kind: "example" } };
  const draft = { profile_draft: { channel: "mattermost", profile_id: "MP0000000000AA" } };
  const nullable = { ...legacy, message_layout: null, route_id: null };
  expect(TestDestinationBody.parse(legacy)).toEqual(legacy);
  expect(TestDestinationBody.parse(nullable)).toEqual(nullable);
  expect(TestDestinationBody.parse(draft)).toEqual(draft);
  expect(TestDestinationBody.safeParse({}).success).toBe(false);
  expect(TestDestinationBody.safeParse({ ...legacy, ...draft }).success).toBe(false);
  expect(TestDestinationBody.safeParse({ ...draft, route_id: null }).success).toBe(false);
});

function passed(): DestinationTestResult {
  return {
    steps: [
      { name: "message", duration_ms: 120, error_class: "none", response_status: 201 },
      { name: "press", duration_ms: 80, error_class: "none", response_status: 200 },
    ],
    health: { state: "healthy" },
    request_log_run: "CR0000000000AA",
  };
}

interface Call {
  method: string;
  url: string;
  body: unknown;
}

let calls: Call[];
let answer: () => Response;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  calls = [];
  answer = () => reply(200, passed());
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const raw = init?.body;
    calls.push({
      method: init?.method ?? "GET",
      url,
      body: typeof raw === "string" ? JSON.parse(raw) : null,
    });
    return Promise.resolve(answer());
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

async function renderTest(
  source: PreviewSource | null = { kind: "alert_group", id: "AG000000001290" },
  permissions: Permission[] = ["destinations:test", "templates:preview", "routes:write"],
  destinations: DestinationRef[] = DESTINATIONS,
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, OLGA, "admin", permissions);
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Switching first={source} destinations={destinations} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(page.getByText("before")).toBeVisible();
}

/** The test message of a preview whose Alert Group and draft change by a button each. */
function Switching({
  first,
  destinations,
}: {
  first: PreviewSource | null;
  destinations: DestinationRef[];
}) {
  const [source, setSource] = useState(first);
  const [layout, setLayout] = useState(LAYOUT);
  return (
    <>
      <p>before</p>
      <button
        type="button"
        onClick={() => setSource({ kind: "alert_group", id: "AG000000001287" })}
      >
        Show another Alert Group
      </button>
      <button type="button" onClick={() => setLayout({ ...LAYOUT, show_links: false })}>
        Edit the draft
      </button>
      <MessageLayoutTestMessage
        routeId={LAYOUT_ROUTE_ID}
        destinations={destinations}
        layout={layout}
        source={source}
      />
    </>
  );
}

describe("testMessageRequest", () => {
  test("names the Alert Group the preview shows, or the example, with the layout and the Route", () => {
    expect(testMessageRequest("RT1", LAYOUT, { kind: "alert_group", id: "AG1" })).toEqual({
      source: { kind: "alert_group", alert_group_id: "AG1" },
      message_layout: LAYOUT,
      route_id: "RT1",
    });
    expect(testMessageRequest("RT1", LAYOUT, { kind: "example" })).toEqual({
      source: { kind: "example" },
      message_layout: LAYOUT,
      route_id: "RT1",
    });
  });
});

describe("Send test message", () => {
  test("sends the unsaved layout with the shown Alert Group to the chosen Destination, and shows the steps", async () => {
    await renderTest();
    await userEvent.selectOptions(page.getByLabelText("Destination"), "DS0000000000TG");
    await userEvent.selectOptions(page.getByLabelText("Destination"), "DS0000000000MM");
    await page.getByRole("button", { name: "Send test message" }).click();
    await expect
      .element(page.getByTestId("layout-test-sent"))
      .toHaveTextContent("Sent to infra-notice");
    // One call, the Destination test: no Route is saved and no Root message touched.
    expect(calls).toHaveLength(1);
    const call = calls[0];
    expect(call?.method).toBe("POST");
    expect(call?.url).toBe("/api/v1/destinations/DS0000000000MM/tests");
    const body: DestinationTestRequest = {
      source: { kind: "alert_group", alert_group_id: "AG000000001290" },
      message_layout: LAYOUT,
      route_id: LAYOUT_ROUTE_ID,
    };
    expect(call?.body).toEqual(body);
    await expect.element(page.getByTestId("test-step").first()).toMatchTextContent("Message: Sent");
    await expect.element(page.getByTestId("test-step").nth(1)).toMatchTextContent("Button press");
  });

  test("from the example when the preview shows it", async () => {
    await renderTest({ kind: "example" });
    await page.getByRole("button", { name: "Send test message" }).click();
    await expect.element(page.getByTestId("layout-test-sent")).toBeVisible();
    expect(calls[0]?.body).toMatchObject({ source: { kind: "example" } });
  });

  test("a failed step shows its class, and nothing says it was sent", async () => {
    answer = () =>
      reply(200, {
        ...passed(),
        steps: [
          {
            name: "message",
            duration_ms: 30,
            error_class: "fatal",
            response_status: 403,
            error: "The bot is not a member of the channel.",
          },
        ],
        health: { state: "broken" },
      });
    await renderTest();
    await page.getByRole("button", { name: "Send test message" }).click();
    const step = page.getByTestId("test-step");
    await expect.element(step).toHaveAttribute("data-class", "fatal");
    await expect.element(step).toMatchTextContent("Message: Refused");
    expect(page.getByTestId("layout-test-sent").elements()).toHaveLength(0);
  });

  test("a refusal says why", async () => {
    answer = () =>
      reply(
        422,
        problem(422, {
          detail: "The details of this Alert Group are past retention.",
          errors: [{ pointer: "/source/alert_group_id", code: "unknown_id" }],
        }),
      );
    await renderTest();
    await page.getByRole("button", { name: "Send test message" }).click();
    await expect.element(page.getByTestId("layout-test-error")).toBeVisible();
    expect(page.getByTestId("layout-test-sent").elements()).toHaveLength(0);
  });

  test("waits for the preview's source and for a draft that can be sent", async () => {
    await renderTest(null);
    await expect.element(page.getByRole("button", { name: "Send test message" })).toBeDisabled();
  });

  test("a Route without Destinations says so", async () => {
    await renderTest(undefined, undefined, []);
    await expect
      .element(page.getByTestId("layout-test-none"))
      .toHaveTextContent("The Route has no Destination to send a test message to.");
    expect(page.getByRole("button", { name: "Send test message" }).elements()).toHaveLength(0);
  });

  test("a result goes once the Alert Group or the draft changes, so that it never names another message", async () => {
    await renderTest();
    for (const change of ["Show another Alert Group", "Edit the draft"]) {
      await page.getByRole("button", { name: "Send test message" }).click();
      await expect
        .element(page.getByTestId("layout-test-sent"))
        .toHaveTextContent("Sent to infra-notice");
      await page.getByRole("button", { name: change }).click();
      await expect.element(page.getByTestId("layout-test-sent")).not.toBeInTheDocument();
      expect(page.getByTestId("test-step").elements()).toHaveLength(0);
    }
  });

  test("offers no outgoing webhook, which ignores the layout", async () => {
    await renderTest(undefined, undefined, [
      { id: "DS0000000000WH", name: "chat-webhook", type: "webhook", health: { state: "healthy" } },
      ...DESTINATIONS,
    ]);
    expect(
      Array.from(
        page.getByLabelText("Destination").element().querySelectorAll("option"),
        (o) => o.textContent,
      ),
    ).toEqual(["infra-notice", "infra-telegram"]);
  });

  test("is not there without destinations:test", async () => {
    await renderTest(undefined, ["templates:preview", "routes:read"]);
    expect(page.getByTestId("layout-test-message").elements()).toHaveLength(0);
    expect(page.getByRole("button", { name: "Send test message" }).elements()).toHaveLength(0);
  });

  test("in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderTest();
    await page.getByRole("button", { name: "Отправить тестовое сообщение" }).click();
    await expect
      .element(page.getByTestId("layout-test-sent"))
      .toHaveTextContent("Отправлено в infra-notice");
    await expect.element(page.getByLabelText("Место доставки")).toBeVisible();
  });
});
