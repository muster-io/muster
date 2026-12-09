// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The form of a Maintenance window in a real browser, against a stand-in API (C-34.FR-3, FR-4, FR-20, C-34.AC-16):
// "Start maintenance" offers the presets of `maintenance.presets` and "Until" and sends a minute before now and the end
// as RFC 3339 with the offset of the profile's time zone, "Reason" and "Let Urgent Alert Groups through", now being the
// server's, from the Date of its answers, so that a browser whose clock runs ahead or behind still opens the window now
// with the length of its preset; "Plan a window" takes a start and an end on the wall clock of that zone; a window
// refused with 422 shows the refusal at its field; "Change" of an active window shows its fixed start, sends it as read
// with the new end and the version as If-Match, and a window changed elsewhere offers to read it again — in English and
// in Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { listMaintenanceWindows } from "../api/gen/endpoints/maintenance-windows/maintenance-windows";
import type { MaintenanceWindow } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import {
  type MaintenanceApi,
  PAYMENTS,
  installMaintenanceApi,
  maintenanceWindow,
  newMaintenanceApi,
  requestsTo,
} from "../test/fixtures/maintenance-windows";
import { PETR, seedSession } from "../test/fixtures/schedules";
import { MaintenanceWindowForm, type WindowFormMode } from "./maintenance-window-form";

/** Wednesday 9 December 2026, 10:00 UTC: 11:00 in Berlin, the profile's time zone. */
const NOW = new Date("2026-12-09T10:00:00Z");
const CREATE = "/api/v1/maintenance-windows";

let api: MaintenanceApi;

/**
 * A read of the API before the form opens, as the section's read of the windows is: the SPA takes the server's clock
 * from the Date of its answer.
 */
async function readFromServer(): Promise<void> {
  await listMaintenanceWindows();
}

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  api = newMaintenanceApi(NOW);
  installMaintenanceApi(api);
  await readFromServer();
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

/** Renders the form for the Team payments, with the profile's time zone (Europe/Berlin unless given). */
async function renderForm(
  mode: WindowFormMode,
  options: { window?: MaintenanceWindow; timeZone?: string } = {},
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "responder", ["maintenance:read", "maintenance:write"]);
  if (options.timeZone !== undefined) {
    const zone = options.timeZone;
    queryClient.setQueryData<SessionRead>(SESSION_QUERY_KEY, (read) =>
      read?.session == null
        ? read
        : {
            ...read,
            session: { ...read.session, user: { ...read.session.user, time_zone: zone } },
          },
    );
  }
  const saved = vi.fn();
  const cancelled = vi.fn();
  const reloaded = vi.fn();
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <MaintenanceWindowForm
          mode={mode}
          object={{ ...PAYMENTS }}
          {...(options.window === undefined ? {} : { window: options.window })}
          onCancel={cancelled}
          onSaved={saved}
          onReload={reloaded}
        />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { saved, cancelled, reloaded };
}

const form = () => page.getByTestId("maintenance-window-form");
const radio = (name: string) => page.getByRole("radio", { name, exact: true });

describe("Start maintenance", () => {
  test("offers the presets and Until, and sends a minute before now and now plus the preset with the profile's offset", async () => {
    const { saved } = await renderForm("start");
    await expect
      .element(form().getByRole("group", { name: "How long" }))
      .toHaveTextContent("How long30 minutes1 hour2 hours4 hoursUntil");
    await expect.element(radio("30 minutes")).toBeChecked();
    await expect
      .element(page.getByTestId("maintenance-zone"))
      .toHaveTextContent("Times are in your time zone, Europe/Berlin.");
    await radio("1 hour").click();
    await page.getByLabelText("Reason").fill("deploy");
    await page.getByLabelText("Let Urgent Alert Groups through").click();
    await page.getByRole("button", { name: "Start maintenance" }).click();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    // A minute back, which the server opens at its now.
    expect(requestsTo(api, "POST", CREATE).map((r) => r.body)).toEqual([
      {
        object: { type: "team", id: PAYMENTS.id },
        start: "2026-12-09T10:59:00+01:00",
        end: "2026-12-09T12:00:00+01:00",
        reason: "deploy",
        urgent_passes: true,
      },
    ]);
    expect(saved.mock.calls[0]?.[0]).toMatchObject({
      state: "active",
      start: "2026-12-09T10:00:00Z",
      end: "2026-12-09T11:00:00Z",
    });
  });

  test.each([
    ["30 seconds ahead of", 30 * 1000],
    ["10 minutes behind", -10 * 60 * 1000],
  ])(
    "opens the window now with the preset's length when the browser's clock runs %s the server's",
    async (_, skew) => {
      vi.setSystemTime(NOW.getTime() + skew);
      await readFromServer();
      const { saved } = await renderForm("start");
      await radio("1 hour").click();
      await page.getByRole("button", { name: "Start maintenance" }).click();
      await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
      // The span the server's now gives, whatever the browser's clock says.
      expect(requestsTo(api, "POST", CREATE)[0]?.body).toMatchObject({
        start: "2026-12-09T10:59:00+01:00",
        end: "2026-12-09T12:00:00+01:00",
      });
      const opened: MaintenanceWindow | undefined = saved.mock.calls[0]?.[0];
      expect(opened).toMatchObject({
        state: "active",
        start: "2026-12-09T10:00:00Z",
        end: "2026-12-09T11:00:00Z",
      });
      expect(Date.parse(opened?.end ?? "") - Date.parse(opened?.start ?? "")).toBe(60 * 60 * 1000);
    },
  );

  test("Until starts with an hour from the server's now, not the browser's", async () => {
    // 11:05 in Berlin on the server, 10:50 in the browser.
    api.now = new Date(NOW.getTime() + 5 * 60 * 1000);
    vi.setSystemTime(NOW.getTime() - 10 * 60 * 1000);
    await readFromServer();
    await renderForm("start");
    await radio("Until").click();
    // An hour on from 11:05, on the next quarter hour; the browser's clock would give 12:00.
    await expect.element(page.getByLabelText("End")).toHaveValue("2026-12-09T12:15");
  });

  test("Until takes an end on the wall clock of the profile's time zone, not the browser's", async () => {
    await renderForm("start", { timeZone: "Asia/Kolkata" });
    await radio("Until").click();
    const end = page.getByLabelText("End");
    // An hour from 15:30 in Kolkata, on the next quarter hour.
    await expect.element(end).toHaveValue("2026-12-09T16:30");
    await end.fill("2026-12-10T08:15");
    await page.getByRole("button", { name: "Start maintenance" }).click();
    await vi.waitFor(() => expect(requestsTo(api, "POST", CREATE)).toHaveLength(1));
    expect(requestsTo(api, "POST", CREATE)[0]?.body).toMatchObject({
      start: "2026-12-09T15:29:00+05:30",
      end: "2026-12-10T08:15:00+05:30",
      reason: "",
      urgent_passes: false,
    });
  });

  test("an end refused with 422 shows its refusal under the choices", async () => {
    api.refuse = { status: 422, errors: [{ pointer: "/end", code: "out_of_range" }] };
    const { saved } = await renderForm("start");
    await page.getByRole("button", { name: "Start maintenance" }).click();
    await expect
      .element(page.getByTestId("maintenance-end-error"))
      .toHaveTextContent(
        "The end must be after the start and after now, at most 7 days after the start.",
      );
    expect(saved).not.toHaveBeenCalled();
  });
});

describe("Plan a window", () => {
  test("sends the start and the end entered in the profile's time zone", async () => {
    const { saved } = await renderForm("plan");
    const start = page.getByLabelText("Start", { exact: true });
    const end = page.getByLabelText("End", { exact: true });
    // From the next whole hour, two hours long.
    await expect.element(start).toHaveValue("2026-12-09T12:00");
    await expect.element(end).toHaveValue("2026-12-09T14:00");
    await start.fill("2026-12-12T02:00");
    await end.fill("2026-12-12T04:00");
    await page.getByLabelText("Reason").fill("Alertmanager upgrade");
    await page.getByRole("button", { name: "Plan a window" }).click();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(requestsTo(api, "POST", CREATE)[0]?.body).toEqual({
      object: { type: "team", id: PAYMENTS.id },
      start: "2026-12-12T02:00:00+01:00",
      end: "2026-12-12T04:00:00+01:00",
      reason: "Alertmanager upgrade",
      urgent_passes: false,
    });
  });

  test("an end before the start is refused at the End field, a past start at the Start field", async () => {
    const { saved } = await renderForm("plan");
    api.refuse = { status: 422, errors: [{ pointer: "/end", code: "out_of_range" }] };
    await page.getByLabelText("Start", { exact: true }).fill("2026-12-12T04:00");
    await page.getByLabelText("End", { exact: true }).fill("2026-12-12T02:00");
    await page.getByRole("button", { name: "Plan a window" }).click();
    const endError = page.getByTestId("maintenance-end-error");
    await expect
      .element(endError)
      .toHaveTextContent(
        "The end must be after the start and after now, at most 7 days after the start.",
      );
    await expect
      .element(page.getByLabelText("End", { exact: true }))
      .toHaveAttribute("aria-invalid", "true");
    await expect
      .element(page.getByLabelText("Start", { exact: true }))
      .toHaveAttribute("aria-invalid", "false");
    expect(requestsTo(api, "POST", CREATE)[0]?.body).toMatchObject({
      start: "2026-12-12T04:00:00+01:00",
      end: "2026-12-12T02:00:00+01:00",
    });

    // Changing the field forgets the refusal; a past start is refused at the Start field.
    await page.getByLabelText("End", { exact: true }).fill("2026-12-12T06:00");
    await expect.element(endError).not.toBeInTheDocument();
    api.refuse = { status: 422, errors: [{ pointer: "/start", code: "out_of_range" }] };
    await page.getByRole("button", { name: "Plan a window" }).click();
    await expect
      .element(page.getByTestId("maintenance-start-error"))
      .toHaveTextContent("The start must not be in the past or more than 90 days ahead.");
    expect(saved).not.toHaveBeenCalled();
  });

  test("a refusal the form has no field for shows as a whole", async () => {
    api.refuse = {
      status: 422,
      errors: [{ pointer: "/object/id", code: "maintenance_object_builtin" }],
    };
    await renderForm("plan");
    await page.getByRole("button", { name: "Plan a window" }).click();
    await expect
      .element(page.getByTestId("maintenance-form-error"))
      .toHaveTextContent("Muster's own Integration never has a Maintenance window.");
  });
});

describe("Change", () => {
  const active = maintenanceWindow({
    start: "2026-12-09T09:30:17Z",
    end: "2026-12-09T10:30:00Z",
    reason: "deploy",
  });

  test("of an active window shows its fixed start and sends it as read with the new end and If-Match", async () => {
    api.windows = [active];
    const { saved } = await renderForm("change", { window: active });
    await expect
      .element(page.getByTestId("maintenance-fixed-start"))
      .toHaveTextContent("Start: 10:30. The start of an active window does not change.");
    await expect.element(page.getByLabelText("Start", { exact: true })).not.toBeInTheDocument();
    const end = page.getByLabelText("End", { exact: true });
    await expect.element(end).toHaveValue("2026-12-09T11:30");
    await expect.element(page.getByLabelText("Reason")).toHaveValue("deploy");
    await end.fill("2026-12-09T13:00");
    await page.getByRole("button", { name: "Save" }).click();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    const [put] = requestsTo(api, "PUT", `/api/v1/maintenance-windows/${active.id}`);
    expect(put?.ifMatch).toBe('"1"');
    expect(put?.body).toEqual({
      object: { type: "team", id: PAYMENTS.id },
      start: "2026-12-09T09:30:17Z",
      end: "2026-12-09T13:00:00+01:00",
      reason: "deploy",
      urgent_passes: false,
    });
  });

  test("of a window changed elsewhere says so and offers Reload", async () => {
    api.windows = [{ ...active, etag: '"2"' }];
    const { reloaded, saved } = await renderForm("change", { window: active });
    await page.getByLabelText("End", { exact: true }).fill("2026-12-09T13:00");
    await page.getByRole("button", { name: "Save" }).click();
    await expect
      .element(page.getByTestId("maintenance-form-error"))
      .toHaveTextContent("Someone else changed this window. Reload to see the changes.Reload");
    await page.getByRole("button", { name: "Reload" }).click();
    expect(reloaded).toHaveBeenCalledOnce();
    expect(saved).not.toHaveBeenCalled();
  });

  test("of a planned window takes a new start", async () => {
    const planned = maintenanceWindow({
      id: "MW0000000000PL",
      start: "2026-12-12T01:00:00Z",
      end: "2026-12-12T03:00:00Z",
      state: "planned",
    });
    api.windows = [planned];
    await renderForm("change", { window: planned });
    const start = page.getByLabelText("Start", { exact: true });
    await expect.element(start).toHaveValue("2026-12-12T02:00");
    await start.fill("2026-12-12T01:00");
    await page.getByRole("button", { name: "Save" }).click();
    await vi.waitFor(() =>
      expect(requestsTo(api, "PUT", `/api/v1/maintenance-windows/${planned.id}`)).toHaveLength(1),
    );
    expect(
      requestsTo(api, "PUT", `/api/v1/maintenance-windows/${planned.id}`)[0]?.body,
    ).toMatchObject({ start: "2026-12-12T01:00:00+01:00", end: "2026-12-12T03:00:00Z" });
  });
});

describe("in Russian", () => {
  test("names the presets, the fields and the refusals in Russian", async () => {
    await i18n.changeLanguage("ru");
    api.refuse = { status: 422, errors: [{ pointer: "/end", code: "out_of_range" }] };
    await renderForm("start");
    await expect
      .element(form().getByRole("group", { name: "На сколько" }))
      .toHaveTextContent("На сколько30 минут1 час2 часа4 часаДо");
    await expect.element(page.getByLabelText("Причина")).toBeVisible();
    await expect.element(page.getByLabelText("Пропускать срочные группы алертов")).toBeVisible();
    await radio("До").click();
    await expect.element(page.getByLabelText("Конец")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Начать обслуживание" }));
    await expect
      .element(page.getByTestId("maintenance-until-error"))
      .toHaveTextContent(
        "Конец должен быть позже начала и позже текущего момента, но не дальше чем через 7 дней после начала.",
      );
  });
});
