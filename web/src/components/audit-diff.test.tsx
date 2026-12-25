// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The names of the changed fields in the Audit log: every field that the server records for a resource type has one in
// English and Russian, and a field without one shows its JSON pointer. A changed Secret shows only that it changed. The
// entries of Maintenance windows show their start, end and early close in the time zone of the profile (C-34.FR-4).

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, describe, expect, test } from "vitest";
import { render } from "vitest-browser-react";

import type { AuditDiffEntry } from "../api/gen/model";
import i18n from "../i18n";
import { PETR, seedSession } from "../test/fixtures/schedules";
import { AuditDiff, fieldLabel } from "./audit-diff";

/** Every resource type with a diff and the pointers the server writes for it. */
const AUDITED: Record<string, readonly string[]> = {
  user: [
    "/name",
    "/login",
    "/email",
    "/role",
    "/status",
    "/password",
    "/sign_in_method",
    "/time_zone",
    "/language",
  ],
  service_account: ["/name", "/role", "/status"],
  integration: [
    "/name",
    "/description",
    "/connection_mode",
    "/static_labels",
    "/duplicate_window_seconds",
    "/heartbeat/enabled",
    "/heartbeat/timeout_seconds",
    "/deleted_at",
  ],
  oidc_settings: [
    "/enabled",
    "/display_name",
    "/issuer_url",
    "/client_id",
    "/client_secret",
    "/client_secret_expires_on",
    "/scopes",
    "/groups_claim",
    "/group_mappings",
    "/unmatched_role",
    "/sync_role",
    "/skip_totp_with_idp_mfa",
    "/proxy/enabled",
    "/proxy/type",
    "/proxy/address",
    "/proxy/username",
    "/proxy/password",
  ],
  message_profile: ["/name", "/owning_team_id", "/managed_by", "/document"],
  organization: [
    "/totp_required",
    "/buttons",
    "/direct_messages",
    "/default_message_profile_id",
    "/message_label_exclusions",
    "/managed_by",
    "/message_status_styles/firing/emoji",
    "/message_status_styles/firing/color",
    "/message_status_styles/acknowledged/emoji",
    "/message_status_styles/acknowledged/color",
    "/message_status_styles/snoozed/emoji",
    "/message_status_styles/snoozed/color",
    "/message_status_styles/resolved/emoji",
    "/message_status_styles/resolved/color",
    "/message_status_styles/storm/emoji",
    "/message_status_styles/storm/color",
  ],
  route: [
    "/name",
    "/description",
    "/matchers",
    "/urgent",
    "/minimum_severity",
    "/group_key",
    "/destination_ids",
    "/destination_entries",
    "/deliver_to_teams",
    "/run_team_chains",
    "/message_labels",
    "/own_message_labels",
    "/message_layout",
    "/own_message_layout",
    "/policy/reopen_window_seconds",
    "/policy/grace_period_seconds",
    "/policy/urgent_rise_removes_ack",
    "/policy/snooze_durations_seconds",
    "/policy/thread_batching_window_seconds",
    "/policy/storm_threshold",
    "/policy/language",
    "/policy/templates/root_message",
    "/policy/templates/line",
    "/policy/templates/ack_timeout_notice",
    "/policy/ack_timeout/enabled",
    "/policy/ack_timeout/first_interval_seconds",
    "/policy/reminders/enabled",
    "/policy/reminders/first_interval_seconds",
    "/policy/reminders/cap_seconds",
    "/policy/auto_unacknowledge",
    "/policy/loud_events",
    "/policy/new_alerts_remove_ack",
    "/deleted_at",
    "/route_ids",
  ],
  lookup_table: ["/name", "/description", "/columns", "/entries"],
  link_rule: ["/name", "/matchers", "/scope/type", "/scope/label", "/url_template"],
  connection: [
    "/name",
    "/server_url",
    "/bot_api_base_url",
    "/update_mode",
    "/base_url",
    "/event_delivery",
    "/push_secret",
    "/event_mode",
    "/app_token",
    "/slack_signing_secret",
    "/bot_token",
    "/limiter/limit",
    "/limiter/per_seconds",
    "/proxy/enabled",
    "/proxy/type",
    "/proxy/address",
    "/proxy/username",
    "/proxy/password",
    "/deleted_at",
  ],
  destination: [
    "/name",
    "/connection_id",
    "/team_id",
    "/channel_id",
    "/mentions",
    "/buttons",
    "/limiter/limit",
    "/limiter/per_seconds",
    "/deleted_at",
  ],
  maintenance_window: [
    "/object/type",
    "/object/id",
    "/start",
    "/end",
    "/reason",
    "/urgent_passes",
    "/closed_at",
  ],
};

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("fieldLabel", () => {
  test.each(["en", "ru"])("names every audited field in %s", async (language) => {
    await i18n.changeLanguage(language);
    for (const [resourceType, pointers] of Object.entries(AUDITED)) {
      for (const pointer of pointers) {
        const label = fieldLabel(i18n.t, resourceType, pointer);
        expect(label, `${resourceType} ${pointer}`).not.toBe(pointer);
        expect(label, `${resourceType} ${pointer}`).not.toMatch(/^[a-z]+(\.[a-zA-Z]+)+$/);
      }
    }
  });

  test("distinguishes profile contents and the Organization default", async () => {
    expect(fieldLabel(i18n.t, "message_profile", "/document")).toBe("Message profile content");
    expect(fieldLabel(i18n.t, "organization", "/default_message_profile_id")).toBe(
      "Default Message profile",
    );
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "message_profile", "/document")).toBe("Содержимое профиля сообщений");
    expect(fieldLabel(i18n.t, "organization", "/default_message_profile_id")).toBe(
      "Профиль сообщений по умолчанию",
    );
  });

  test("names the Role of a Service account", async () => {
    expect(fieldLabel(i18n.t, "service_account", "/role")).toBe("Role");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "service_account", "/role")).toBe("Роль");
  });

  test("names the rows of a Lookup table and the URL template of a Link rule", async () => {
    expect(fieldLabel(i18n.t, "lookup_table", "/entries")).toBe("Rows");
    expect(fieldLabel(i18n.t, "link_rule", "/url_template")).toBe("URL template");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "lookup_table", "/entries")).toBe("Строки");
    expect(fieldLabel(i18n.t, "link_rule", "/url_template")).toBe("Шаблон URL");
  });

  test("names the server URL, the token and the limiter of a Connection", async () => {
    expect(fieldLabel(i18n.t, "connection", "/server_url")).toBe("Server URL");
    // The diff does not say the Connection's type: the token is named for a bot and a bridge alike.
    expect(fieldLabel(i18n.t, "connection", "/bot_token")).toBe("Token");
    expect(fieldLabel(i18n.t, "connection", "/limiter/limit")).toBe("Rate limit: requests");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "connection", "/server_url")).toBe("URL сервера");
    expect(fieldLabel(i18n.t, "connection", "/bot_token")).toBe("Токен");
  });

  test("names the fields of a Bridge and a Telegram Connection as their forms do", async () => {
    expect(fieldLabel(i18n.t, "connection", "/base_url")).toBe("Base URL");
    expect(fieldLabel(i18n.t, "connection", "/event_delivery")).toBe("Event delivery");
    expect(fieldLabel(i18n.t, "connection", "/push_secret")).toBe("Push secret");
    expect(fieldLabel(i18n.t, "connection", "/bot_api_base_url")).toBe("Bot API base URL");
    expect(fieldLabel(i18n.t, "connection", "/update_mode")).toBe("Update mode");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "connection", "/base_url")).toBe("Базовый URL");
    expect(fieldLabel(i18n.t, "connection", "/event_delivery")).toBe("Доставка событий");
    expect(fieldLabel(i18n.t, "connection", "/push_secret")).toBe("Секрет push-отправки");
    expect(fieldLabel(i18n.t, "connection", "/bot_api_base_url")).toBe("Базовый URL Bot API");
    expect(fieldLabel(i18n.t, "connection", "/update_mode")).toBe("Режим получения обновлений");
  });

  test("names the fields of a Slack Connection as its form does, its secrets among them", async () => {
    expect(fieldLabel(i18n.t, "connection", "/event_mode")).toBe("Event mode");
    expect(fieldLabel(i18n.t, "connection", "/app_token")).toBe("App-level token");
    expect(fieldLabel(i18n.t, "connection", "/slack_signing_secret")).toBe("Slack signing secret");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "connection", "/event_mode")).toBe("Режим событий");
    expect(fieldLabel(i18n.t, "connection", "/app_token")).toBe("Токен уровня приложения");
    expect(fieldLabel(i18n.t, "connection", "/slack_signing_secret")).toBe("Секрет подписи Slack");
  });

  test("names the Minimum severity of a Route, and keeps the label of the former urgent mark", async () => {
    expect(fieldLabel(i18n.t, "route", "/minimum_severity")).toBe("Minimum severity");
    expect(fieldLabel(i18n.t, "route", "/urgent")).toBe("Urgent");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "route", "/minimum_severity")).toBe("Минимальная важность маршрута");
  });

  test("names the changed fields of a Schedule", async () => {
    expect(fieldLabel(i18n.t, "schedule", "/rotation_layers")).toBe("Rotation layers");
    expect(fieldLabel(i18n.t, "schedule", "/main")).toBe("Main Schedule");
    expect(fieldLabel(i18n.t, "schedule", "/gap_alert")).toBe("Gap alert");
    expect(fieldLabel(i18n.t, "schedule", "/time_zone")).toBe("Time zone");
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "schedule", "/rotation_layers")).toBe("Слои ротации");
    expect(fieldLabel(i18n.t, "schedule", "/gap_alert")).toBe("Оповещение о дыре");
  });

  test("names the Destinations and the delivery fields of a Route", async () => {
    expect(fieldLabel(i18n.t, "route", "/destination_ids")).toBe("Destinations");
    expect(fieldLabel(i18n.t, "route", "/destination_entries")).toBe("Destinations");
    expect(fieldLabel(i18n.t, "route", "/deliver_to_teams")).toBe(
      "Also to the Teams from the label",
    );
    expect(fieldLabel(i18n.t, "route", "/run_team_chains")).toBe(
      "Run the Teams' Escalation chains",
    );
    expect(fieldLabel(i18n.t, "team", "/destination_entries")).toBe("Destinations of the Team");
    expect(fieldLabel(i18n.t, "route", "/policy/thread_batching_window_seconds")).toBe(
      "Thread batching window (seconds)",
    );
    expect(fieldLabel(i18n.t, "route", "/policy/storm_threshold")).toBe(
      "Storm threshold (new Alert Groups per minute)",
    );
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "route", "/destination_ids")).toBe("Места доставки");
    expect(fieldLabel(i18n.t, "route", "/destination_entries")).toBe("Места доставки");
    expect(fieldLabel(i18n.t, "route", "/deliver_to_teams")).toBe("Ещё командам из метки");
    expect(fieldLabel(i18n.t, "team", "/destination_entries")).toBe("Места доставки команды");
  });

  test("names the Connection, team, channel, Mentions and limiter of a Destination", async () => {
    expect(fieldLabel(i18n.t, "destination", "/connection_id")).toBe("Connection");
    expect(fieldLabel(i18n.t, "destination", "/team_id")).toBe("Team");
    expect(fieldLabel(i18n.t, "destination", "/channel_id")).toBe("Channel");
    expect(fieldLabel(i18n.t, "destination", "/mentions")).toBe("Mentions");
    expect(fieldLabel(i18n.t, "destination", "/buttons")).toBe("Buttons");
    expect(fieldLabel(i18n.t, "organization", "/buttons")).toBe("Buttons");
    expect(fieldLabel(i18n.t, "destination", "/limiter/per_seconds")).toBe(
      "Rate limit: period (seconds)",
    );
    await i18n.changeLanguage("ru");
    expect(fieldLabel(i18n.t, "destination", "/channel_id")).toBe("Канал");
    expect(fieldLabel(i18n.t, "destination", "/mentions")).toBe("Упоминания");
    expect(fieldLabel(i18n.t, "destination", "/buttons")).toBe("Кнопки");
    expect(fieldLabel(i18n.t, "organization", "/buttons")).toBe("Кнопки");
  });

  test("shows the pointer of a field without a name", () => {
    expect(fieldLabel(i18n.t, "service_account", "/unknown")).toBe("/unknown");
    expect(fieldLabel(i18n.t, "api_token", "/name")).toBe("/name");
    expect(fieldLabel(i18n.t, null, "/role")).toBe("/role");
  });
});

describe("AuditDiff", () => {
  test("shows a replaced bot token of a Connection as a changed Secret, never its value", async () => {
    const screen = await render(
      <I18nextProvider i18n={i18n}>
        <AuditDiff
          resourceType="connection"
          diff={[
            {
              pointer: "/server_url",
              before: "http://old.example.org",
              after: "http://127.0.0.1:18065",
            },
            { pointer: "/bot_token", secret_changed: true },
          ]}
        />
      </I18nextProvider>,
    );
    const diff = screen.getByTestId("audit-diff");
    await expect.element(diff).toBeVisible();
    const text = diff.element().textContent;
    expect(text).toContain("Token:changed");
    expect(text).toContain("Server URL:http://old.example.org");
    expect(text).not.toContain("mm-dev-token");
  });

  test.each([
    {
      language: "en",
      lines: [
        "Base URL:http://127.0.0.1:18094→changed tohttp://127.0.0.1:18094/prefix",
        "Event delivery:poll→changed topush",
        "Token:changed",
        "Push secret:changed",
      ],
    },
    {
      language: "ru",
      lines: [
        "Базовый URL:http://127.0.0.1:18094→изменено наhttp://127.0.0.1:18094/prefix",
        "Доставка событий:poll→изменено наpush",
        "Токен:изменено",
        "Секрет push-отправки:изменено",
      ],
    },
  ])(
    "names the changed fields of a Bridge Connection in $language",
    async ({ language, lines }) => {
      await i18n.changeLanguage(language);
      const screen = await render(
        <I18nextProvider i18n={i18n}>
          <AuditDiff
            resourceType="connection"
            diff={[
              {
                pointer: "/base_url",
                before: "http://127.0.0.1:18094",
                after: "http://127.0.0.1:18094/prefix",
              },
              { pointer: "/event_delivery", before: "poll", after: "push" },
              { pointer: "/bot_token", secret_changed: true },
              { pointer: "/push_secret", secret_changed: true },
            ]}
          />
        </I18nextProvider>,
      );
      await expect.element(screen.getByTestId("audit-diff")).toBeVisible();
      const rows = Array.from(
        screen.getByTestId("audit-diff").element().children,
        (row) => row.textContent ?? "",
      );
      expect(rows).toEqual(lines);
    },
  );

  test.each([
    {
      language: "en",
      labels: {
        own: "Own message layout",
        layout: "Message layout",
        yes: "yes",
        no: "no",
        to: "changed to",
      },
    },
    {
      language: "ru",
      labels: {
        own: "Свой макет сообщения",
        layout: "Макет сообщения",
        yes: "да",
        no: "нет",
        to: "изменено на",
      },
    },
  ])(
    "names the message layout of a Route in $language, with the layout before and after",
    async ({ language, labels }) => {
      await i18n.changeLanguage(language);
      const before = {
        order: ["fields", "text", "labels", "alerts"],
        fields: [
          { field: "severity" },
          { field: "route" },
          { field: "teams" },
          { field: "started" },
        ],
        show_summary: true,
        show_description: true,
        show_labels: true,
        show_alerts: true,
        alerts_listed: 5,
        show_links: true,
      };
      const after = {
        ...before,
        order: ["fields", "alerts", "text", "labels"],
        fields: [...before.fields, { field: "firing_total" }, { field: "label", label: "cluster" }],
        show_description: false,
      };
      const screen = await render(
        <I18nextProvider i18n={i18n}>
          <AuditDiff
            resourceType="route"
            diff={[
              { pointer: "/own_message_layout", before: false, after: true },
              { pointer: "/message_layout", before, after },
            ]}
          />
        </I18nextProvider>,
      );
      await expect.element(screen.getByTestId("audit-diff")).toBeVisible();
      const rows = Array.from(
        screen.getByTestId("audit-diff").element().children,
        (row) => row.textContent ?? "",
      );
      expect(rows).toEqual([
        `${labels.own}:${labels.no}→${labels.to}${labels.yes}`,
        `${labels.layout}:${JSON.stringify(before)}→${labels.to}${JSON.stringify(after)}`,
      ]);
    },
  );

  test.each([
    {
      language: "en",
      lines: [
        'Loud events:["new_alert_group"]→changed to["new_alert_group","reopen"]',
        "New Alerts remove the acknowledgement:no→changed toyes",
      ],
    },
    {
      language: "ru",
      lines: [
        'Громкие события:["new_alert_group"]→изменено на["new_alert_group","reopen"]',
        "Новые алерты снимают подтверждение:нет→изменено нада",
      ],
    },
  ])("names the Loud and Quiet fields of a Route in $language", async ({ language, lines }) => {
    await i18n.changeLanguage(language);
    const screen = await render(
      <I18nextProvider i18n={i18n}>
        <AuditDiff
          resourceType="route"
          diff={[
            {
              pointer: "/policy/loud_events",
              before: ["new_alert_group"],
              after: ["new_alert_group", "reopen"],
            },
            { pointer: "/policy/new_alerts_remove_ack", before: false, after: true },
          ]}
        />
      </I18nextProvider>,
    );
    await expect.element(screen.getByTestId("audit-diff")).toBeVisible();
    const rows = Array.from(
      screen.getByTestId("audit-diff").element().children,
      (row) => row.textContent ?? "",
    );
    expect(rows).toEqual(lines);
  });

  test.each([
    {
      language: "en",
      created: [
        "Object type:—→changed toTeam",
        "Object:—→changed toTM0000000000PA",
        "Start:—→changed toDec 9, 2026, 11:00",
        "End:—→changed toDec 9, 2026, 11:30",
        "Reason:—→changed todeploy",
        "Let Urgent Alert Groups through:—→changed tono",
      ],
      closed: [
        "End:Dec 9, 2026, 11:30→changed toDec 9, 2026, 11:10",
        "Closed early at:—→changed toDec 9, 2026, 11:10",
      ],
    },
    {
      language: "ru",
      created: [
        "Тип объекта:—→изменено наКоманда",
        "Объект:—→изменено наTM0000000000PA",
        "Начало:—→изменено на9 дек. 2026 г., 11:00",
        "Конец:—→изменено на9 дек. 2026 г., 11:30",
        "Причина:—→изменено наdeploy",
        "Пропускать срочные группы алертов:—→изменено нанет",
      ],
      closed: [
        "Конец:9 дек. 2026 г., 11:30→изменено на9 дек. 2026 г., 11:10",
        "Закрыто досрочно:—→изменено на9 дек. 2026 г., 11:10",
      ],
    },
  ])(
    "shows the entries maintenance_window.* with their diff, times in the profile's zone, in $language",
    async ({ language, created, closed }) => {
      await i18n.changeLanguage(language);
      const queryClient = new QueryClient();
      seedSession(queryClient, PETR, "admin", ["audit-log:read"]);
      const shown = async (diff: AuditDiffEntry[]) => {
        const screen = await render(
          <I18nextProvider i18n={i18n}>
            <QueryClientProvider client={queryClient}>
              <AuditDiff resourceType="maintenance_window" diff={diff} />
            </QueryClientProvider>
          </I18nextProvider>,
        );
        await expect.element(screen.getByTestId("audit-diff")).toBeVisible();
        const rows = Array.from(
          screen.getByTestId("audit-diff").element().children,
          (row) => row.textContent ?? "",
        );
        await screen.unmount();
        return rows;
      };
      // maintenance_window.created: every field from nothing.
      expect(
        await shown([
          { pointer: "/object/type", after: "team" },
          { pointer: "/object/id", after: "TM0000000000PA" },
          { pointer: "/start", after: "2026-12-09T10:00:00Z" },
          { pointer: "/end", after: "2026-12-09T10:30:00Z" },
          { pointer: "/reason", after: "deploy" },
          { pointer: "/urgent_passes", after: false },
        ]),
      ).toEqual(created);
      // maintenance_window.updated by End now: the end and the early close.
      expect(
        await shown([
          { pointer: "/end", before: "2026-12-09T10:30:00Z", after: "2026-12-09T10:10:00Z" },
          { pointer: "/closed_at", before: null, after: "2026-12-09T10:10:00Z" },
        ]),
      ).toEqual(closed);
    },
  );
});
