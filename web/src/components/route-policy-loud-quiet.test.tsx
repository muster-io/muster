// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Loud and Quiet" of the Route editor in a real browser (C-36.FR-9, FR-11, AC-1, AC-10): the seven tick
// boxes in the order of MentionEvent, the note on what is always Loud and "New Alerts remove the acknowledgement" with
// its explanation; the profiles' values; "Ack timeout" unavailable while the ack timeout is off, keeping its stored
// value; a policy without the two fields read as the Paging profile's, and a save that always sends both; the refusals;
// "Learn more"; the read-only section; and the Russian texts.

import { zodResolver } from "@hookform/resolvers/zod";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useForm } from "react-hook-form";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";
import { z } from "zod";

import type { MentionEvent, RoutePolicy } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import {
  type LoudQuietErrors,
  type LoudQuietValues,
  RoutePolicyLoudQuiet,
  RoutePolicyLoudQuietReadOnly,
  loudQuietSchema,
  loudQuietValues,
  withLoudQuiet,
} from "./route-policy-loud-quiet";

const HOUR = 3600;

const ALL: MentionEvent[] = [
  "new_alert_group",
  "new_alerts",
  "reopen",
  "ack_timeout",
  "snooze_ended",
  "rise_to_urgent",
  "storm_started",
];

const BOXES = [
  "New Alert Group",
  "New Alerts",
  "Reopen",
  "Ack timeout",
  "End of Snooze",
  "Rise to critical",
  "Start of a Storm",
];

/** The Paging profile's policy, as defaults.md gives it. */
const PAGING: RoutePolicy = {
  reopen_window_seconds: 900,
  grace_period_seconds: 900,
  urgent_rise_removes_ack: true,
  snooze_durations_seconds: [HOUR, 4 * HOUR, 24 * HOUR],
  thread_batching_window_seconds: 60,
  storm_threshold: 20,
  language: "en",
  templates: { root_message: null, line: null, ack_timeout_notice: null },
  ack_timeout: { enabled: true, first_interval_seconds: 900 },
  reminders: { enabled: true, first_interval_seconds: 4 * HOUR, cap_seconds: 24 * HOUR },
  auto_unacknowledge: false,
  loud_events: ALL,
  new_alerts_remove_ack: false,
};

/** The Informational profile's policy: no ack timeout, no Reminders, Loud only for a new Alert Group. */
const INFORMATIONAL: RoutePolicy = {
  ...PAGING,
  ack_timeout: { ...PAGING.ack_timeout, enabled: false },
  reminders: { ...PAGING.reminders, enabled: false },
  loud_events: ["new_alert_group"],
};

const schema = z.object(loudQuietSchema);

function Harness({
  policy,
  onSave,
  errors = {},
}: {
  policy: RoutePolicy;
  onSave: (p: RoutePolicy) => void;
  errors?: LoudQuietErrors;
}) {
  const form = useForm<LoudQuietValues>({
    resolver: zodResolver(schema),
    defaultValues: loudQuietValues(policy),
  });
  return (
    <form noValidate onSubmit={form.handleSubmit((v) => onSave(withLoudQuiet(policy, v)))}>
      <RoutePolicyLoudQuiet
        id="lq"
        register={(name) => form.register(name)}
        ackTimeoutEnabled={policy.ack_timeout.enabled}
        errors={errors}
      />
      <button type="submit">Save</button>
    </form>
  );
}

function providers(children: ReactNode) {
  // "Learn more" reads the documentation version from the session, which the root route has read.
  const queryClient = new QueryClient();
  queryClient.setQueryData(SESSION_QUERY_KEY, {
    session: null,
    ended: false,
  } satisfies SessionRead);
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nextProvider>
  );
}

async function renderSection(policy: RoutePolicy, errors: LoudQuietErrors = {}) {
  const onSave = vi.fn<(p: RoutePolicy) => void>();
  await render(providers(<Harness policy={policy} onSave={onSave} errors={errors} />));
  return { onSave };
}

const section = () => page.getByTestId("route-loud-quiet");
const box = (name: string) => page.getByRole("checkbox", { name, exact: true });
const removeAck = () => box("New Alerts remove the acknowledgement");
const save = () => page.getByRole("button", { name: "Save" }).click();
const labels = () =>
  [...section().getByTestId("route-loud-events").element().querySelectorAll("label")].map(
    (l) => l.textContent,
  );
const ticked = () =>
  [
    ...section()
      .getByTestId("route-loud-events")
      .element()
      .querySelectorAll<HTMLInputElement>("input[type=checkbox]"),
  ].map((i) => i.checked);

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the values of the section", () => {
  test("a policy without the two fields reads as the Paging profile's", () => {
    const { loud_events: _loud, new_alerts_remove_ack: _remove, ...earlier } = PAGING;
    expect(loudQuietValues(earlier)).toEqual({
      loud_new_alert_group: true,
      loud_new_alerts: true,
      loud_reopen: true,
      loud_ack_timeout: true,
      loud_snooze_ended: true,
      loud_rise_to_urgent: true,
      loud_storm_started: true,
      new_alerts_remove_ack: false,
    });
  });

  test("a save sends both fields, the Loud events in the order of MentionEvent", () => {
    const { loud_events: _loud, new_alerts_remove_ack: _remove, ...earlier } = PAGING;
    const values: LoudQuietValues = {
      ...loudQuietValues({ ...PAGING, loud_events: [] }),
      loud_storm_started: true,
      loud_new_alert_group: true,
    };
    expect(withLoudQuiet(earlier, values)).toEqual({
      ...earlier,
      loud_events: ["new_alert_group", "storm_started"],
      new_alerts_remove_ack: false,
    });
    expect(withLoudQuiet(PAGING, { ...values, new_alerts_remove_ack: true })).toMatchObject({
      loud_events: ["new_alert_group", "storm_started"],
      new_alerts_remove_ack: true,
    });
  });
});

describe("RoutePolicyLoudQuiet", () => {
  test("lists the seven Loud events in order, the note and the removal of the acknowledgement", async () => {
    await renderSection(PAGING);
    await expect.element(page.getByRole("group", { name: "Loud and Quiet" })).toBeVisible();
    await expect
      .element(page.getByRole("group", { name: "Loud and Quiet" }))
      .toHaveAccessibleDescription(
        "Which events of this Route are Loud. A Quiet event is still delivered, without Mentions and without a sound where the messenger allows it. Whom to mention is set on each Destination.",
      );
    expect(labels()).toEqual(BOXES);
    expect(ticked()).toEqual([true, true, true, true, true, true, true]);
    for (const name of BOXES) {
      await expect.element(box(name)).toBeEnabled();
    }
    await expect
      .element(page.getByTestId("route-loud-quiet-always"))
      .toHaveTextContent(
        "Pages of Escalation chains, Reminders, Takeovers and the Mention of an Owner who loses an acknowledgement are always Loud.",
      );
    await expect.element(removeAck()).not.toBeChecked();
    await expect
      .element(removeAck())
      .toHaveAccessibleDescription(
        "An acknowledged Alert Group becomes firing without an Owner when a new Alert joins it; its Escalation chains, or its ack timeout, start over.",
      );
  });

  test("links to the page on Loud and Quiet with Learn more", async () => {
    await renderSection(PAGING);
    const link = section().getByRole("link", {
      name: "Learn more: Loud and Quiet (opens in a new tab)",
    });
    await expect.element(link).toHaveTextContent("Learn more");
    await expect
      .element(link)
      .toHaveAttribute(
        "href",
        "https://muster-io.github.io/muster/latest/concepts/loud-and-quiet/",
      );
    await expect.element(link).toHaveAttribute("data-docs", "field.loud_quiet");
  });

  test("the Informational profile ticks only New Alert Group, with Ack timeout unavailable", async () => {
    const { onSave } = await renderSection(INFORMATIONAL);
    expect(ticked()).toEqual([true, false, false, false, false, false, false]);
    await expect.element(box("Ack timeout")).toBeDisabled();
    await expect
      .element(box("Ack timeout"))
      .toHaveAccessibleDescription("The ack timeout is off on this Route");
    await expect.element(removeAck()).not.toBeChecked();
    await save();
    await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
    expect(onSave.mock.calls[0]?.[0]).toEqual({
      ...INFORMATIONAL,
      loud_events: ["new_alert_group"],
      new_alerts_remove_ack: false,
    });
  });

  test("an unavailable Ack timeout keeps its stored value, and the other boxes save as shown", async () => {
    const { onSave } = await renderSection({ ...INFORMATIONAL, loud_events: ALL });
    await expect.element(box("Ack timeout")).toBeDisabled();
    await expect.element(box("Ack timeout")).toBeChecked();
    await box("New Alerts").click();
    await box("Start of a Storm").click();
    await removeAck().click();
    await save();
    await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
    expect(onSave.mock.calls[0]?.[0]).toMatchObject({
      loud_events: ["new_alert_group", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent"],
      new_alerts_remove_ack: true,
    });
  });

  test("shows the refusals of the API in the section", async () => {
    await renderSection(PAGING, { loud_events: "duplicate", new_alerts_remove_ack: "invalid" });
    await expect
      .element(section().getByRole("alert"))
      .toHaveTextContent("This value is listed twice.");
    await expect.element(removeAck()).toHaveAttribute("aria-invalid", "true");
    await expect.element(removeAck()).toHaveAccessibleDescription(/This value is not valid\./);
  });

  test("speaks Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderSection(INFORMATIONAL);
    await expect
      .element(page.getByRole("group", { name: "Громкие и тихие события" }))
      .toBeVisible();
    await expect
      .element(page.getByRole("group", { name: "Громкие и тихие события" }))
      .toHaveAccessibleDescription(
        "Какие события этого маршрута громкие. Тихое событие всё равно доставляется — без упоминаний и, где мессенджер это позволяет, без звука. Кого упоминать, задаётся в каждом месте доставки.",
      );
    expect(labels()).toEqual([
      "Новая группа алертов",
      "Новые алерты",
      "Переоткрытие",
      "Тайм-аут подтверждения",
      "Конец откладывания",
      "Переход в критические",
      "Начало шторма",
    ]);
    await expect
      .element(box("Тайм-аут подтверждения"))
      .toHaveAccessibleDescription("На этом маршруте тайм-аут подтверждения выключен");
    await expect
      .element(page.getByTestId("route-loud-quiet-always"))
      .toHaveTextContent(
        "Вызовы людей цепочками эскалации, напоминания, перехваты и упоминание владельца, потерявшего подтверждение, всегда громкие.",
      );
    await expect
      .element(box("Новые алерты снимают подтверждение"))
      .toHaveAccessibleDescription(
        "Подтверждённая группа алертов снова становится активной без владельца, когда в неё приходит новый алерт; её цепочки эскалации или тайм-аут подтверждения начинаются заново.",
      );
    await expect
      .element(
        section().getByRole("link", {
          name: "Подробнее: Громкие и тихие события (откроется в новой вкладке)",
        }),
      )
      .toBeVisible();
  });
});

describe("RoutePolicyLoudQuietReadOnly", () => {
  test("shows the same ticks, unavailable, with Learn more", async () => {
    await render(
      providers(
        <RoutePolicyLoudQuietReadOnly
          id="lq"
          policy={{
            ...INFORMATIONAL,
            loud_events: ["new_alert_group", "ack_timeout"],
            new_alerts_remove_ack: true,
          }}
        />,
      ),
    );
    await expect.element(page.getByRole("group", { name: "Loud and Quiet" })).toBeVisible();
    expect(labels()).toEqual(BOXES);
    expect(ticked()).toEqual([true, false, false, true, false, false, false]);
    for (const name of [...BOXES, "New Alerts remove the acknowledgement"]) {
      await expect.element(box(name)).toBeDisabled();
    }
    await expect.element(removeAck()).toBeChecked();
    await expect
      .element(box("Ack timeout"))
      .toHaveAccessibleDescription("The ack timeout is off on this Route");
    await expect
      .element(section().getByRole("link", { name: /^Learn more: Loud and Quiet/ }))
      .toBeVisible();
  });

  test("reads a policy without the two fields as all seven Loud", async () => {
    const { loud_events: _loud, new_alerts_remove_ack: _remove, ...earlier } = PAGING;
    await render(providers(<RoutePolicyLoudQuietReadOnly id="lq" policy={earlier} />));
    await expect.element(section()).toBeVisible();
    expect(ticked()).toEqual([true, true, true, true, true, true, true]);
    await expect.element(removeAck()).not.toBeChecked();
    await expect.element(box("Ack timeout")).not.toHaveAccessibleDescription(/off on this Route/);
  });
});
