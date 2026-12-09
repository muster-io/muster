// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The form of a Maintenance window (C-34.FR-3, FR-4, FR-20) in a dialog, a full-screen sheet on a phone. "Start
// maintenance" opens a window from now until a preset of `maintenance.presets` or a time entered ("Until"); "Plan a
// window" takes a start and an end; "Change" takes the end of an active window, whose start is fixed, and the start and
// the end of a planned one. Each has "Reason" and "Let Urgent Alert Groups through", whose "Learn more" opens the
// section on Urgent Alert Groups of the page on Maintenance windows. The times are entered and shown in the time zone
// of the profile and sent as RFC 3339 with its offset. "Now" is the server's, from the Date of its latest answer, so a
// browser whose clock runs ahead or behind still opens the window now with the length of its preset. A refusal of the
// server (422) shows at its field, one the form has no field for as a whole, and a window changed elsewhere meanwhile
// (412) offers to read it again.

import { useMutation } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  createMaintenanceWindow,
  updateMaintenanceWindow,
} from "../api/gen/endpoints/maintenance-windows/maintenance-windows";
import type {
  MaintenanceWindow,
  MaintenanceWindowInput,
  MaintenanceWindowObject,
} from "../api/gen/model";
import { fieldErrorText, isApiError, isStale, problemText, serverNow } from "../lib/api";
import { SHEET } from "../lib/commands";
import {
  MAINTENANCE_LIMITS,
  MAINTENANCE_PRESETS,
  type StartChoice,
  daysText,
  enteredSpan,
  inputValue,
  objectTypeText,
  presetLabel,
  startSpan,
  windowTime,
} from "../lib/maintenance";
import { useTimeFormat } from "../lib/time";
import { DocsLink } from "./docs-link";
import { useNow } from "./relative-time";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { cn } from "./ui/utils";

/** What the form does: open a window from now, plan one, or change one. */
export type WindowFormMode = "start" | "plan" | "change";

/** The fields a refusal of the server may name, by its pointer. */
type Field = "start" | "end" | "reason";

const FIELDS: Readonly<Record<string, Field>> = {
  "/start": "start",
  "/end": "end",
  "/reason": "reason",
};

/** What the form says about a refusal of a window, or of its End now or Delete, as a whole. */
export function windowProblemText(t: TFunction, err: unknown): string {
  if (isStale(err)) {
    return t("maintenance.errors.stale");
  }
  if (isApiError(err)) {
    switch (err.code) {
      case "maintenance_window_ended":
        return t("maintenance.errors.ended");
      case "maintenance_window_active":
        return t("maintenance.errors.active");
      case "maintenance_window_planned":
        return t("maintenance.errors.planned");
      default:
        break;
    }
  }
  return problemText(t, err);
}

/** What the form says about the code of a refused field. */
function fieldText(t: TFunction, pointer: string, code: string): string {
  switch (code) {
    case "out_of_range":
      if (pointer === "/end") {
        return t("maintenance.errors.endOutOfRange", {
          days: daysText(t, MAINTENANCE_LIMITS.longestDays),
        });
      }
      return pointer === "/start"
        ? t("maintenance.errors.startOutOfRange", {
            days: daysText(t, MAINTENANCE_LIMITS.aheadDays),
          })
        : fieldErrorText(t, code);
    case "unsupported":
      return pointer === "/start" ? t("maintenance.errors.startFixed") : fieldErrorText(t, code);
    case "maintenance_object_builtin":
      return t("maintenance.errors.builtin");
    case "unknown_id":
      return t("maintenance.errors.unknownObject");
    default:
      return fieldErrorText(t, code);
  }
}

/** The refusals of a save: those at the fields the form shows, and the texts of the rest. */
function refusalsOf(
  t: TFunction,
  err: unknown,
  shown: readonly Field[],
): { at: Partial<Record<Field, string>>; whole: string[] } {
  const at: Partial<Record<Field, string>> = {};
  const whole: string[] = [];
  if (err === null || err === undefined) {
    return { at, whole };
  }
  const errors = isApiError(err) ? (err.errors ?? []) : [];
  if (errors.length === 0) {
    return { at, whole: [windowProblemText(t, err)] };
  }
  for (const e of errors) {
    const field = FIELDS[e.pointer];
    const text = fieldText(t, e.pointer, e.code);
    if (field !== undefined && shown.includes(field)) {
      at[field] ??= text;
    } else {
      whole.push(text);
    }
  }
  return { at, whole };
}

/** The end "Until" starts with: an hour from now, on the next quarter hour. */
function defaultUntil(now: number): Date {
  const quarter = 15 * 60 * 1000;
  return new Date(Math.ceil((now + 60 * 60 * 1000) / quarter) * quarter);
}

/** The span "Plan a window" starts with: from the next whole hour, two hours long. */
function defaultPlan(now: number): { start: Date; end: Date } {
  const hour = 60 * 60 * 1000;
  const start = new Date(Math.ceil((now + 1) / hour) * hour);
  return { start, end: new Date(start.getTime() + 2 * hour) };
}

/** A choice of "Start maintenance": a pill holding a radio, as the Snooze dialog shows its choices. */
function ChoicePill({
  name,
  checked,
  onSelect,
  label,
  testId,
}: {
  name: string;
  checked: boolean;
  onSelect: () => void;
  label: string;
  testId: string;
}) {
  return (
    <label
      className={cn(
        "inline-flex min-h-9 max-w-full cursor-pointer items-center rounded-lg border px-3 py-1 text-sm font-medium whitespace-nowrap has-focus-visible:ring-3 has-focus-visible:ring-ring/50",
        checked
          ? "border-primary bg-primary text-primary-foreground"
          : "bg-background hover:bg-muted",
      )}
      data-testid={testId}
    >
      <input type="radio" name={name} className="sr-only" checked={checked} onChange={onSelect} />
      {label}
    </label>
  );
}

/** A `datetime-local` field of the form with its refusal under it. */
function TimeField({
  id,
  label,
  value,
  onChange,
  error,
  testId,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  error: string | undefined;
  testId: string;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type="datetime-local"
        className="w-full min-w-0 sm:w-56"
        value={value}
        aria-invalid={error !== undefined}
        aria-describedby={error === undefined ? undefined : `${id}-error`}
        data-testid={testId}
        onChange={(e) => onChange(e.target.value)}
      />
      {error !== undefined && (
        <p id={`${id}-error`} className="text-sm text-destructive" data-testid={`${testId}-error`}>
          {error}
        </p>
      )}
    </div>
  );
}

export interface MaintenanceWindowFormProps {
  mode: WindowFormMode;
  /** The Integration, Route or Team the window covers. */
  object: MaintenanceWindowObject;
  /** The window that "Change" changes, as read. */
  window?: MaintenanceWindow;
  onCancel: () => void;
  onSaved: (saved: MaintenanceWindow) => void;
  /** Reads the window again, which a change made elsewhere meanwhile asks for. */
  onReload?: () => void;
}

export function MaintenanceWindowForm({
  mode,
  object,
  window,
  onCancel,
  onSaved,
  onReload,
}: MaintenanceWindowFormProps) {
  const { t, i18n } = useTranslation();
  const locale = i18n.resolvedLanguage ?? "en";
  const id = useId();
  const { timeZone } = useTimeFormat();
  const [initial] = useState(() => {
    const now = serverNow();
    const plan = defaultPlan(now);
    return {
      until: inputValue(defaultUntil(now), timeZone),
      start: inputValue(window?.start ?? plan.start, timeZone),
      end: inputValue(window?.end ?? plan.end, timeZone),
    };
  });
  const [choice, setChoice] = useState<StartChoice>({
    kind: "preset",
    seconds: MAINTENANCE_PRESETS[0] ?? 30 * 60,
  });
  const [until, setUntil] = useState(initial.until);
  const [start, setStart] = useState(initial.start);
  const [end, setEnd] = useState(initial.end);
  const [reason, setReason] = useState(window?.reason ?? "");
  const [urgent, setUrgent] = useState(window?.urgent_passes ?? false);
  const save = useMutation({
    mutationFn: (input: MaintenanceWindowInput) =>
      window === undefined
        ? createMaintenanceWindow(input)
        : updateMaintenanceWindow(window.id, input, { headers: { "If-Match": window.etag } }),
    onSuccess: onSaved,
  });
  // The start of an active window is fixed: "Change" shows it and sends it as read.
  const fixedStart = mode === "change" && window?.state === "active";
  const shown: Field[] =
    mode === "start"
      ? ["end", "reason"]
      : fixedStart
        ? ["end", "reason"]
        : ["start", "end", "reason"];
  const refusals = refusalsOf(t, save.error, shown);
  const span = (now: Date) =>
    mode === "start"
      ? startSpan(choice, until, now, timeZone)
      : enteredSpan(start, end, timeZone, window);
  const now = useNow();
  const ready = span(new Date(now)) !== undefined;
  const forget = () => {
    if (!save.isPending) {
      save.reset();
    }
  };
  return (
    <form
      noValidate
      className="flex min-w-0 flex-col gap-4"
      data-testid="maintenance-window-form"
      onSubmit={(e) => {
        e.preventDefault();
        // "Start maintenance" counts from the moment of the press, on the server's clock.
        const sent = span(new Date(serverNow()));
        if (sent === undefined || save.isPending) {
          return;
        }
        save.mutate({
          object: { type: object.type, id: object.id },
          start: sent.start,
          end: sent.end,
          reason: reason.trim(),
          urgent_passes: urgent,
        });
      }}
    >
      {mode === "start" && (
        <fieldset className="flex min-w-0 flex-col gap-2">
          <legend className="mb-2 text-sm font-medium">{t("maintenance.form.howLong")}</legend>
          <div className="flex flex-wrap gap-2">
            {MAINTENANCE_PRESETS.map((seconds) => (
              <ChoicePill
                key={seconds}
                name={`${id}-choice`}
                checked={choice.kind === "preset" && choice.seconds === seconds}
                onSelect={() => {
                  setChoice({ kind: "preset", seconds });
                  forget();
                }}
                label={presetLabel(t, seconds)}
                testId={`maintenance-preset-${seconds}`}
              />
            ))}
            <ChoicePill
              name={`${id}-choice`}
              checked={choice.kind === "until"}
              onSelect={() => {
                setChoice({ kind: "until" });
                forget();
              }}
              label={t("maintenance.until")}
              testId="maintenance-preset-until"
            />
          </div>
          {choice.kind === "until" ? (
            <TimeField
              id={`${id}-until`}
              label={t("maintenance.form.end")}
              value={until}
              onChange={(value) => {
                setUntil(value);
                forget();
              }}
              error={refusals.at.end}
              testId="maintenance-until"
            />
          ) : (
            refusals.at.end !== undefined && (
              <p className="text-sm text-destructive" data-testid="maintenance-end-error">
                {refusals.at.end}
              </p>
            )
          )}
        </fieldset>
      )}
      {mode !== "start" && (
        <div className="flex min-w-0 flex-wrap items-start gap-3">
          {fixedStart && window !== undefined ? (
            <p className="text-sm" data-testid="maintenance-fixed-start">
              {t("maintenance.form.started", {
                time: windowTime(window.start, new Date(now), timeZone, locale),
              })}
            </p>
          ) : (
            <TimeField
              id={`${id}-start`}
              label={t("maintenance.form.start")}
              value={start}
              onChange={(value) => {
                setStart(value);
                forget();
              }}
              error={refusals.at.start}
              testId="maintenance-start"
            />
          )}
          <TimeField
            id={`${id}-end`}
            label={t("maintenance.form.end")}
            value={end}
            onChange={(value) => {
              setEnd(value);
              forget();
            }}
            error={refusals.at.end}
            testId="maintenance-end"
          />
        </div>
      )}
      <p className="text-xs text-muted-foreground wrap-anywhere" data-testid="maintenance-zone">
        {t("maintenance.form.timeZone", { zone: timeZone })}
      </p>
      {!ready && (
        <p className="text-sm text-destructive" role="alert">
          {t("maintenance.form.incomplete")}
        </p>
      )}
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor={`${id}-reason`}>{t("maintenance.reason")}</Label>
        <textarea
          id={`${id}-reason`}
          rows={2}
          maxLength={2000}
          className="w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-1.5 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive dark:bg-input/30"
          value={reason}
          aria-invalid={refusals.at.reason !== undefined}
          aria-describedby={refusals.at.reason === undefined ? undefined : `${id}-reason-error`}
          onChange={(e) => {
            setReason(e.target.value);
            forget();
          }}
        />
        {refusals.at.reason !== undefined && (
          <p id={`${id}-reason-error`} className="text-sm text-destructive">
            {refusals.at.reason}
          </p>
        )}
      </div>
      <div className="flex items-start gap-2">
        <input
          id={`${id}-urgent`}
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          checked={urgent}
          aria-describedby={`${id}-urgent-hint`}
          onChange={(e) => {
            setUrgent(e.target.checked);
            forget();
          }}
        />
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5">
            <Label htmlFor={`${id}-urgent`} className="leading-snug">
              {t("maintenance.urgentPasses")}
            </Label>
            <DocsLink
              to="field.maintenance_urgent"
              kind="learn_more"
              about={t("docs.fields.maintenanceUrgent")}
            />
          </span>
          <p id={`${id}-urgent-hint`} className="text-xs text-muted-foreground">
            {t("maintenance.form.urgentHint")}
          </p>
        </div>
      </div>
      {refusals.whole.length > 0 && (
        <Alert variant="destructive" data-testid="maintenance-form-error">
          <AlertDescription className="flex flex-col gap-2 text-current">
            {refusals.whole.map((text) => (
              <span key={text}>{text}</span>
            ))}
            {isStale(save.error) && onReload !== undefined && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="w-fit"
                onClick={onReload}
              >
                {t("common.reload")}
              </Button>
            )}
          </AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" disabled={!ready || save.isPending} aria-busy={save.isPending}>
          {mode === "start"
            ? t("maintenance.start")
            : mode === "plan"
              ? t("maintenance.plan")
              : t("common.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}

export interface MaintenanceWindowDialogProps extends Omit<MaintenanceWindowFormProps, "onCancel"> {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** The form in a dialog; the form is mounted only while the dialog is open, so each opening starts afresh. */
export function MaintenanceWindowDialog({
  open,
  onOpenChange,
  mode,
  object,
  ...rest
}: MaintenanceWindowDialogProps) {
  const { t } = useTranslation();
  const title =
    mode === "start"
      ? t("maintenance.start")
      : mode === "plan"
        ? t("maintenance.plan")
        : t("maintenance.form.changeTitle");
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        closeLabel={t("common.close")}
        className={SHEET}
        data-testid="maintenance-window-dialog"
      >
        <DialogHeader>
          <DialogTitle className="pr-8 wrap-anywhere">{title}</DialogTitle>
          <DialogDescription className="wrap-anywhere">
            {t("maintenance.form.description", {
              type: objectTypeText(t, object.type),
              name: object.name,
            })}
          </DialogDescription>
        </DialogHeader>
        {open && (
          <MaintenanceWindowForm
            mode={mode}
            object={object}
            onCancel={() => onOpenChange(false)}
            {...rest}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
