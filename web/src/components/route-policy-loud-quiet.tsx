// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Loud and Quiet" of the Route editor (C-36.FR-1, FR-9, FR-11; C-08.FR-1): a tick box per Loud event, in
// the order of MentionEvent, the note on what stays Loud on every Route, and "New Alerts remove the acknowledgement". A
// new Route starts with the values of its profile; a policy without the two fields reads as the Paging profile's, all
// seven Loud and the acknowledgement kept, and a save always sends both. "Ack timeout" is unavailable while the Route's
// ack timeout is off and keeps its value; the editor ticks it when the person turns the ack timeout on. "Learn more"
// sits beside the title. Without routes:write the section shows the same tick boxes, unavailable.

import type { TFunction } from "i18next";
import type { ChangeEvent } from "react";
import type { UseFormRegisterReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import type { MentionEvent, RoutePolicy } from "../api/gen/model";
import { fieldErrorText } from "../lib/api";
import { MENTION_EVENTS } from "../lib/mention-entries";
import { DocsLink } from "./docs-link";
import { Label } from "./ui/label";

/** The form field of the tick box of a Loud event. */
export type LoudField = `loud_${MentionEvent}`;

/** The fields of the section in the form of the Route editor. */
export const loudQuietSchema = {
  loud_new_alert_group: z.boolean(),
  loud_new_alerts: z.boolean(),
  loud_reopen: z.boolean(),
  loud_ack_timeout: z.boolean(),
  loud_snooze_ended: z.boolean(),
  loud_rise_to_urgent: z.boolean(),
  loud_storm_started: z.boolean(),
  new_alerts_remove_ack: z.boolean(),
} satisfies Record<LoudField | "new_alerts_remove_ack", z.ZodBoolean>;

export type LoudQuietValues = Record<LoudField, boolean> & { new_alerts_remove_ack: boolean };

/** The pointers of the policy fields in a refusal, by the form field they belong to. */
export const LOUD_QUIET_POINTERS: Record<string, "new_alerts_remove_ack"> = {
  "/policy/new_alerts_remove_ack": "new_alerts_remove_ack",
};

/** Whether a pointer of a refusal is about the Loud events: the list, or one of its items. */
export function isLoudEventsPointer(pointer: string): boolean {
  return pointer === "/policy/loud_events" || pointer.startsWith("/policy/loud_events/");
}

export function loudField(event: MentionEvent): LoudField {
  return `loud_${event}`;
}

export function loudQuietValues(policy: RoutePolicy): LoudQuietValues {
  const loud = new Set<MentionEvent>(policy.loud_events ?? MENTION_EVENTS);
  return {
    loud_new_alert_group: loud.has("new_alert_group"),
    loud_new_alerts: loud.has("new_alerts"),
    loud_reopen: loud.has("reopen"),
    loud_ack_timeout: loud.has("ack_timeout"),
    loud_snooze_ended: loud.has("snooze_ended"),
    loud_rise_to_urgent: loud.has("rise_to_urgent"),
    loud_storm_started: loud.has("storm_started"),
    new_alerts_remove_ack: policy.new_alerts_remove_ack ?? false,
  };
}

/** The policy with the values of the section, both fields always set; every other policy field stays as it was. */
export function withLoudQuiet(policy: RoutePolicy, v: LoudQuietValues): RoutePolicy {
  return {
    ...policy,
    loud_events: MENTION_EVENTS.filter((event) => v[loudField(event)]),
    new_alerts_remove_ack: v.new_alerts_remove_ack,
  };
}

/**
 * The options of the registration of the ack timeout switch that tick "Ack timeout" when the person turns the ack
 * timeout on (C-36.FR-9). Only a change made in the switch calls them: the values the form starts from, those of a
 * stored Route included, tick nothing.
 */
export function ticksAckTimeout(tick: () => void): {
  onChange: (event: ChangeEvent<HTMLInputElement>) => void;
} {
  return {
    onChange: (event) => {
      if (event.target.checked) {
        tick();
      }
    },
  };
}

function eventName(t: TFunction, event: MentionEvent): string {
  switch (event) {
    case "new_alert_group":
      return t("routes.loudQuiet.newAlertGroup");
    case "new_alerts":
      return t("routes.loudQuiet.newAlerts");
    case "reopen":
      return t("routes.loudQuiet.reopen");
    case "ack_timeout":
      return t("routes.loudQuiet.ackTimeout");
    case "snooze_ended":
      return t("routes.loudQuiet.snoozeEnded");
    case "rise_to_urgent":
      return t("routes.loudQuiet.riseToUrgent");
    default:
      return t("routes.loudQuiet.stormStarted");
  }
}

/**
 * A tick box: registered in the form, or, without a field, showing checked and unavailable. Only an unavailable box of
 * the form fades; a read-only tick stays as legible as the browser draws it.
 */
function TickBox({
  id,
  label,
  field,
  checked = false,
  disabled = false,
  hint,
  error,
}: {
  id: string;
  label: string;
  field?: UseFormRegisterReturn;
  checked?: boolean;
  disabled?: boolean;
  hint?: string;
  error?: string;
}) {
  const described = [
    hint === undefined ? null : `${id}-hint`,
    error === undefined ? null : `${id}-error`,
  ]
    .filter((v) => v !== null)
    .join(" ");
  return (
    <div className="flex min-w-0 items-start gap-2">
      <input
        id={id}
        type="checkbox"
        className={`mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring${field === undefined ? "" : " disabled:opacity-50"}`}
        aria-describedby={described === "" ? undefined : described}
        aria-invalid={error === undefined ? undefined : true}
        {...(field ?? { checked, readOnly: true })}
        disabled={disabled}
      />
      <div className="flex min-w-0 flex-col gap-0.5">
        <Label htmlFor={id} className="leading-snug">
          {label}
        </Label>
        {hint !== undefined && (
          <p id={`${id}-hint`} className="text-sm text-muted-foreground">
            {hint}
          </p>
        )}
        {error !== undefined && (
          <p id={`${id}-error`} className="text-sm text-destructive">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}

/** The error codes of a refusal: of the Loud events, and of "New Alerts remove the acknowledgement". */
export interface LoudQuietErrors {
  loud_events?: string;
  new_alerts_remove_ack?: string;
}

interface SectionProps {
  id: string;
  /** The registration of each tick box in the form; without it the section is read-only. */
  register?: (name: keyof LoudQuietValues) => UseFormRegisterReturn;
  /** The values the tick boxes show while they are read-only. */
  values?: LoudQuietValues;
  /** Whether the Route's ack timeout is on: "Ack timeout" is unavailable while it is off. */
  ackTimeoutEnabled: boolean;
  errors?: LoudQuietErrors;
}

function Section({ id, register, values, ackTimeoutEnabled, errors = {} }: SectionProps) {
  const { t } = useTranslation();
  const readOnly = register === undefined;
  return (
    <fieldset
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-intro`}
      className="flex min-w-0 flex-col gap-4"
      data-testid="route-loud-quiet"
    >
      <legend className="mb-2 flex flex-wrap items-baseline gap-x-2 text-base font-semibold">
        <span id={`${id}-title`}>{t("routes.loudQuiet.title")}</span>
        <DocsLink to="field.loud_quiet" kind="learn_more" about={t("routes.loudQuiet.title")} />
      </legend>
      <p id={`${id}-intro`} className="text-sm text-muted-foreground">
        {t("routes.loudQuiet.intro")}
      </p>
      <div className="grid min-w-0 gap-x-6 gap-y-3 sm:grid-cols-2" data-testid="route-loud-events">
        {MENTION_EVENTS.map((event) => {
          const name = loudField(event);
          const ackOff = event === "ack_timeout" && !ackTimeoutEnabled;
          return (
            <TickBox
              key={event}
              id={`${id}-${event}`}
              label={eventName(t, event)}
              field={register?.(name)}
              checked={values?.[name]}
              disabled={readOnly || ackOff}
              hint={ackOff ? t("routes.loudQuiet.ackTimeoutOff") : undefined}
            />
          );
        })}
      </div>
      {errors.loud_events !== undefined && (
        <p className="text-sm text-destructive" role="alert">
          {fieldErrorText(t, errors.loud_events)}
        </p>
      )}
      <p className="text-sm text-muted-foreground" data-testid="route-loud-quiet-always">
        {t("routes.loudQuiet.alwaysLoud")}
      </p>
      <TickBox
        id={`${id}-remove-ack`}
        label={t("routes.loudQuiet.newAlertsRemoveAck")}
        field={register?.("new_alerts_remove_ack")}
        checked={values?.new_alerts_remove_ack}
        disabled={readOnly}
        hint={t("routes.loudQuiet.newAlertsRemoveAckHint")}
        error={
          errors.new_alerts_remove_ack === undefined
            ? undefined
            : fieldErrorText(t, errors.new_alerts_remove_ack)
        }
      />
    </fieldset>
  );
}

export function RoutePolicyLoudQuiet({
  id,
  register,
  ackTimeoutEnabled,
  errors,
}: {
  id: string;
  /** The registration of a field of the section in the form. */
  register: (name: keyof LoudQuietValues) => UseFormRegisterReturn;
  /** The current value of the ack timeout switch in the form. */
  ackTimeoutEnabled: boolean;
  errors: LoudQuietErrors;
}) {
  return (
    <Section id={id} register={register} ackTimeoutEnabled={ackTimeoutEnabled} errors={errors} />
  );
}

/** The section as the editor shows it without routes:write: the same tick boxes, unavailable. */
export function RoutePolicyLoudQuietReadOnly({ id, policy }: { id: string; policy: RoutePolicy }) {
  return (
    <Section
      id={id}
      values={loudQuietValues(policy)}
      ackTimeoutEnabled={policy.ack_timeout.enabled}
    />
  );
}
