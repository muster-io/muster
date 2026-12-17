// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// One step of the step-by-step test in a real browser: its name and outcome, the duration, each request with its folds
// "Request" — the token shown masked as the server sent it — and "Answer", whose body is plain text and never markup;
// a failed request's outcome by its class with the server's English text as its detail; the bot's press by its error
// code; a request that was not sent; "Would mention:" with the reason of an entry that would mention nobody and the
// Owner of a Reminder; the buttons of the Test message; and the presses that reached Muster with the person, the
// button and the time. In English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import {
  runRequest,
  stepResult,
  testButton,
  testPress,
  wouldMention,
  wouldMentionEntry,
} from "../test/fixtures/destination-test-run";
import { DestinationTestStep } from "./destination-test-step";

const PRESS_ERROR =
  "The button press did not reach Muster. Add the host of http://localhost:8081 to ServiceSettings.AllowedUntrustedInternalConnections on the Mattermost server.";

function providers(children: ReactNode) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the step reads only the time zone
      user: { id: "SR0000000000AA", name: "Admin", time_zone: "UTC" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-12-09T12:00:00Z",
      idle_expires_at: "2026-12-09T12:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions: ["destinations:read", "destinations:test"],
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nextProvider>
  );
}

function texts(testId: string): string[] {
  return Array.from(document.querySelectorAll(`[data-testid="${testId}"]`)).map(
    (e) => e.textContent ?? "",
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("DestinationTestStep", () => {
  test("shows the outcome, the folded request with the token masked and the answer as plain text", async () => {
    const step = stepResult("created", {
      requests: [
        runRequest({
          response_body: '<b onclick="x()">posted</b>',
          duration_ms: 40,
        }),
        runRequest({
          name: "press",
          request: {
            method: "POST",
            url: "https://chat.example.org/api/v4/posts/p1/actions/a1",
            headers: [{ name: "Authorization", value: "Bearer [redacted]" }],
            body: null,
          },
          response_status: 200,
          response_body: "",
          duration_ms: 8,
        }),
      ],
      would_mention: wouldMention(
        wouldMentionEntry({ kind: "group", name: "devops" }),
        wouldMentionEntry({ kind: "user", name: "olga", reason: "no_account_link" }),
      ),
      buttons: [testButton("acknowledge", "Ack"), testButton("resolve", "Resolve")],
    });
    await render(providers(<DestinationTestStep step={step} type="mattermost" />));
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    await expect
      .element(page.getByTestId("test-run-step-duration"))
      .toHaveTextContent("Took 48 ms");
    expect(texts("test-run-request-title")).toEqual([
      "Root message: Sent",
      "Button press: Button presses reach Muster.",
    ]);
    await expect
      .element(page.getByTestId("test-run-would-mention"))
      .toHaveTextContent("Would mention: @devops, olga (has no linked Mattermost account)");
    await expect
      .element(page.getByTestId("test-run-buttons"))
      .toHaveTextContent("Buttons: Ack, Resolve");

    // Folded: the request and the answer open only when asked.
    const folds = document.querySelectorAll("details");
    expect(folds).toHaveLength(4);
    expect(Array.from(folds).some((d) => d.open)).toBe(false);
    const first = page.getByTestId("test-run-request").first();
    await first.getByText("Request", { exact: true }).click();
    await expect
      .element(first.getByTestId("rendered-header"))
      .toHaveTextContent("Authorization: Bearer [redacted]");
    await first.getByText("Answer", { exact: true }).click();
    await expect
      .element(first.getByTestId("test-run-answer-status"))
      .toHaveTextContent("Response status: 201");
    await expect
      .element(first.getByTestId("test-run-answer-body"))
      .toHaveTextContent('<b onclick="x()">posted</b>');
    // The answer is text: no element came of it.
    expect(document.querySelector('[data-testid="test-run-answer-body"] b')).toBeNull();
  });

  test("names a failed request by its class with the server's text as its detail, and the press by its code", async () => {
    const step = stepResult("new_alert", {
      requests: [
        runRequest({
          name: "update",
          error_class: "transient",
          response_status: 500,
          response_body: "boom",
          error: "500 Internal Server Error <script>",
        }),
      ],
    });
    const screen = await render(providers(<DestinationTestStep step={step} type="mattermost" />));
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("New Alert: No answer or a temporary error");
    await expect.element(page.getByTestId("test-run-step")).toHaveAttribute("data-failed", "true");
    await expect
      .element(page.getByTestId("test-run-request-title"))
      .toHaveTextContent("Edit of the Root message: No answer or a temporary error");
    await expect
      .element(page.getByTestId("test-run-request-error"))
      .toHaveTextContent("500 Internal Server Error <script>");
    expect(document.querySelector('[data-testid="test-run-request-error"] script')).toBeNull();
    await screen.unmount();

    const pressed = stepResult("created", {
      requests: [
        runRequest(),
        runRequest({
          name: "press",
          error_class: "fatal",
          error_code: "press_not_reached",
          error: PRESS_ERROR,
        }),
      ],
    });
    const second = await render(
      providers(<DestinationTestStep step={pressed} type="mattermost" />),
    );
    // The press fails no step.
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    expect(texts("test-run-request-title")[1]).toBe(
      "Button press: The button press did not reach Muster. Add the host of MUSTER_INGEST_URL to ServiceSettings.AllowedUntrustedInternalConnections on the Mattermost server.",
    );
    expect(texts("test-run-request-error")).toEqual([PRESS_ERROR]);
    await second.unmount();

    // A Telegram Thread reply without a discussion group is not sent, and the step has nothing else to send.
    const notSent = stepResult("reminder", {
      requests: [
        runRequest({
          name: "reply_in_thread",
          request: undefined,
          response_status: null,
          response_body: null,
          duration_ms: 0,
          error: "The channel has no discussion group, so no Thread reply is sent.",
        }),
      ],
      would_mention: wouldMention(wouldMentionEntry({ kind: "owner", name: "admin" })),
    });
    await render(providers(<DestinationTestStep step={notSent} type="telegram" />));
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Reminder: Nothing to send");
    await expect
      .element(page.getByTestId("test-run-request-title"))
      .toHaveTextContent("Thread reply: Not sent");
    await expect
      .element(page.getByTestId("test-run-would-mention"))
      .toHaveTextContent("Would mention: @admin (Owner)");
    expect(document.querySelectorAll("details")).toHaveLength(0);
  });

  test("a later limit does not hide an event the webhook has already received", async () => {
    const step = stepResult("created", {
      requests: [
        runRequest({ name: "event", response_status: 200 }),
        runRequest({
          name: "create",
          error_class: "limited",
          request: undefined,
          response_status: null,
        }),
      ],
    });
    await render(providers(<DestinationTestStep step={step} type="webhook" />));
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent(
        "Created: The rate limit stopped a request after another was sent. Check the requests before trying again.",
      );
    expect(texts("test-run-request-title")).toEqual([
      "Event: Sent",
      "Create: The endpoint's rate limit is reached; nothing was sent. Try again in a few seconds.",
    ]);
  });

  test("names an outgoing webhook's requests with their extracted values and its endpoint's limit", async () => {
    const step = stepResult("created", {
      requests: [
        runRequest({ name: "create", response_status: 200, extracted: { id: "m1" } }),
        runRequest({
          name: "update",
          error_class: "limited",
          request: undefined,
          response_status: null,
        }),
      ],
    });
    await render(providers(<DestinationTestStep step={step} type="webhook" />));
    expect(texts("test-run-request-title")).toEqual([
      "Create: Sent",
      "Update: The endpoint's rate limit is reached; nothing was sent. Try again in a few seconds.",
    ]);
    const first = page.getByTestId("test-run-request").first();
    await first.getByText("Answer", { exact: true }).click();
    await expect.element(first.getByRole("row", { name: "id m1" })).toBeVisible();
  });

  test("lists the presses that reached Muster with the person, the button and the time, in Russian too", async () => {
    const step = stepResult("reminder", {
      requests: [runRequest({ name: "reply_in_thread" })],
      would_mention: wouldMention(wouldMentionEntry({ kind: "owner", name: "admin" })),
      buttons: [
        testButton("acknowledge", "Unack"),
        testButton("still_on_it", "Still on it", "reply"),
        testButton("unacknowledge", "Unack", "reply"),
      ],
    });
    const presses = [
      testPress({
        person: "ivan",
        action: "still_on_it",
        step: "reminder",
        pressed_at: "2026-12-09T10:05:00Z",
      }),
      testPress({ person: "Vera Petrova", action: "unacknowledge", step: "reminder" }),
    ];
    const screen = await render(
      providers(<DestinationTestStep step={step} type="slack" presses={presses} />),
    );
    await expect
      .element(page.getByTestId("test-run-presses").getByRole("heading"))
      .toHaveTextContent("Presses that reached Muster");
    expect(texts("test-run-press-text")).toEqual([
      "A press reached Muster: @ivan, Still on it",
      "A press reached Muster: Vera Petrova, Unacknowledge",
    ]);
    await expect
      .element(page.getByTestId("test-run-press").first().getByRole("time"))
      .toHaveAttribute("datetime", "2026-12-09T10:05:00Z");
    await expect
      .element(page.getByTestId("test-run-reply-buttons"))
      .toHaveTextContent("Buttons of the Thread reply: Still on it, Unack");
    await screen.unmount();

    await i18n.changeLanguage("ru");
    await render(providers(<DestinationTestStep step={step} type="slack" presses={presses} />));
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Напоминание: Отправлено");
    await expect
      .element(page.getByTestId("test-run-presses").getByRole("heading"))
      .toHaveTextContent("Нажатия, дошедшие до Muster");
    expect(texts("test-run-press-text")[0]).toBe("Нажатие дошло до Muster: @ivan, Ещё работаю");
    await expect
      .element(page.getByTestId("test-run-would-mention"))
      .toHaveTextContent("Упомянул бы: @admin (владелец)");
    await expect
      .element(page.getByTestId("test-run-request-title"))
      .toHaveTextContent("Ответ в треде: Отправлено");
  });
});
