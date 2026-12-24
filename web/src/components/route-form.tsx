// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Route editor (C-08.FR-1, FR-2, FR-4, FR-5): the name, the description, the Matchers (none for the Default route),
// the Group key with its preview, the Destinations with their Severity conditions, their health and the Storm banner
// (C-26.FR-1, C-13.FR-11, C-11.FR-9), "Also to the Teams from the label" with "Run the Teams' Escalation chains"
// (C-26.FR-2), the preview "Where alerts go" (C-26.FR-12), the section "Severity, Escalation chains and owner" with the Minimum severity (C-26.FR-8), the Lifecycle section
// (C-09.FR-4, FR-5, FR-9), the Delivery section (the Thread batching window and the Storm threshold of C-11), the Snooze
// durations (C-10.FR-6), the "Ack timeout and Reminders" section (C-17.FR-2), the "Loud and Quiet" section, whose "Ack
// timeout" is ticked when the person turns the ack timeout on (C-36.FR-9), and
// the Message section (C-12.FR-2, FR-3, FR-5) with "Labels in the message" (C-29.FR-2), with the banner of a template that keeps failing (C-12.FR-6). Every
// policy field is shown; a new Route starts with the values of its profile. Without routes:write the editor only shows
// the Route. The Matchers, the Minimum severity and the Group key have "Learn more" beside their labels.

import { zodResolver } from "@hookform/resolvers/zod";
import { hashKey, useMutation, type QueryKey } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { Controller, useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { useGetOrganization } from "../api/gen/endpoints/organization/organization";
import type { DestinationEntry, ProblemError, Route, RouteInput } from "../api/gen/model";
import { fieldErrorText, isApiError, isStale, problemText } from "../lib/api";
import { useMessageProfilesReady } from "../lib/message-profiles";
import { useCan } from "./app-shell";
import { MessageProfileImpact } from "./message-profile-impact";
import { DocsLink } from "./docs-link";
import { GroupKeyEditor } from "./group-key-editor";
import { GroupKeyPreviewPanel, type PreviewQuery } from "./group-key-preview";
import { MESSAGE_LABELS_MAX, sameLabels } from "./message-labels-editor";
import {
  MatcherBuilder,
  type MatcherRow,
  type MatcherRowErrors,
  isEmptyRow,
  matcherErrors,
  matcherRows,
  matchersOf,
  sentRows,
} from "./matcher-builder";
import { RouteChains, CHAIN_ENTRIES_MAX, chainRowsOf } from "./route-chains";
import { RouteDeliveryPreview } from "./route-delivery-preview";
import {
  ENTRIES_MAX,
  RouteDestinations,
  SEVERITY_CONDITIONS,
  entriesOf,
} from "./route-destinations";
import {
  DELIVERY_POINTERS,
  RoutePolicyDelivery,
  RoutePolicyDeliveryReadOnly,
  deliverySchema,
  deliveryValues,
  withDelivery,
} from "./route-policy-delivery";
import {
  LIFECYCLE_POINTERS,
  RoutePolicyLifecycle,
  RoutePolicyLifecycleReadOnly,
  lifecycleSchema,
  lifecycleValues,
  withLifecycle,
} from "./route-policy-lifecycle";
import {
  LOUD_QUIET_POINTERS,
  RoutePolicyLoudQuiet,
  RoutePolicyLoudQuietReadOnly,
  isLoudEventsPointer,
  loudQuietSchema,
  loudQuietValues,
  ticksAckTimeout,
  withLoudQuiet,
} from "./route-policy-loud-quiet";
import {
  LANGUAGE_POINTER,
  MESSAGE_TEMPLATES,
  type MessageTemplate,
  RoutePolicyMessage,
  messageValues,
  templateOfPointer,
  withMessage,
} from "./route-policy-message";
import {
  RoutePolicySnooze,
  RoutePolicySnoozeReadOnly,
  SNOOZE_POINTER,
  sortedDurations,
} from "./route-policy-snooze";
import {
  RoutePolicyTimers,
  RoutePolicyTimersReadOnly,
  TIMERS_POINTERS,
  refineTimers,
  timersSchema,
  timersValues,
  withTimers,
} from "./route-policy-timers";
import { RouteTeamsOption, SharedKeyHint } from "./route-teams-option";
import {
  RouteSeverityAndOwner,
  minimumSeverityName,
  severityAndOwnerSchema,
} from "./route-severity-and-owner";
import { TemplateErrorBanner } from "./template-error-banner";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";

/** The longest name of a Route, in characters, as the API checks it. */
const NAME_MAX = 200;

const ID = "route";

const formSchema = z
  .object({
    name: z.string().trim().min(1, "required").max(NAME_MAX, "too_long"),
    description: z.string(),
    ...severityAndOwnerSchema,
    matchers: z.array(
      z.object({
        key: z.number(),
        label: z.string(),
        op: z.enum(["=", "!=", "=~", "!~"]),
        value: z.string(),
      }),
    ),
    group_key: z.array(z.string()),
    destination_entries: z
      .array(
        z.object({
          destination_id: z.string(),
          severity_condition: z.enum(SEVERITY_CONDITIONS),
        }),
      )
      .max(ENTRIES_MAX, "out_of_range"),
    chain_entries: z
      .array(
        z.object({
          chain_id: z.string(),
          severity_condition: z.enum(SEVERITY_CONDITIONS),
        }),
      )
      .max(CHAIN_ENTRIES_MAX, "out_of_range"),
    deliver_to_teams: z.boolean(),
    run_team_chains: z.boolean(),
    snooze_durations: z.array(z.number().int().min(1)),
    labels: z.object({
      own: z.boolean(),
      names: z
        .array(z.string().trim().min(1, "invalid_format"))
        .max(MESSAGE_LABELS_MAX, "out_of_range"),
    }),
    message: z.object({
      language: z.enum(["en", "ru"]),
      templates: z.object({
        root_message: z.string().nullable(),
        line: z.string().nullable(),
        ack_timeout_notice: z.string().nullable(),
      }),
    }),
    ...lifecycleSchema,
    ...deliverySchema,
    ...timersSchema,
    ...loudQuietSchema,
  })
  .superRefine((v, ctx) => {
    refineTimers(v, ctx);
    if (new Set(v.labels.names).size !== v.labels.names.length) {
      ctx.addIssue({ code: "custom", path: ["labels", "names"], message: "duplicate" });
    }
    const seen = new Set<string>();
    v.destination_entries.forEach((entry, index) => {
      if (seen.has(entry.destination_id)) {
        ctx.addIssue({
          code: "custom",
          path: ["destination_entries", index, "destination_id"],
          message: "duplicate",
        });
      }
      seen.add(entry.destination_id);
    });
    v.matchers.forEach((row, index) => {
      if (!isEmptyRow(row) && row.label.trim() === "") {
        ctx.addIssue({ code: "custom", path: ["matchers", index, "label"], message: "required" });
      }
    });
  });

export type FormValues = z.infer<typeof formSchema>;

export function formValues(base: RouteInput, route?: Route): FormValues {
  return {
    name: base.name,
    description: base.description ?? "",
    minimum_severity: base.minimum_severity ?? "none",
    owning_team_id: route?.owning_team?.id ?? base.owning_team_id ?? "",
    matchers: matcherRows(base.matchers),
    group_key: [...base.group_key],
    destination_entries: entriesOf(base),
    chain_entries: chainRowsOf(base),
    deliver_to_teams: base.deliver_to_teams ?? false,
    run_team_chains: base.run_team_chains ?? true,
    snooze_durations: sortedDurations(base.policy.snooze_durations_seconds),
    labels: { own: base.own_message_labels ?? false, names: [...(base.message_labels ?? [])] },
    message: messageValues(base.policy),
    ...lifecycleValues(base.policy),
    ...deliveryValues(base.policy),
    ...timersValues(base.policy),
    ...loudQuietValues(base.policy),
  };
}

/** The Group key with a label name still typed in the field and not added yet, when it can be added. */
function withDraft(key: readonly string[], draft: string): string[] {
  const name = draft.trim();
  return name === "" || key.includes(name) ? [...key] : [...key, name];
}

/** The input of a save: the fields of the form, and the policy fields it does not show unchanged from base. */
export function inputOf(
  base: RouteInput,
  v: FormValues,
  draft: string,
  isDefault: boolean,
): RouteInput {
  return {
    name: v.name.trim(),
    description: v.description.trim(),
    minimum_severity: v.minimum_severity,
    owning_team_id: v.owning_team_id === "" ? null : v.owning_team_id,
    matchers: isDefault ? [] : matchersOf(v.matchers),
    group_key: withDraft(v.group_key, draft),
    destination_entries: v.destination_entries.map((e) => ({ ...e })),
    chain_entries: v.chain_entries.map((e) => ({ ...e })),
    deliver_to_teams: v.deliver_to_teams,
    run_team_chains: v.run_team_chains,
    own_message_labels: v.labels.own,
    // The list is read only while it is the Route's own; the default one is computed.
    ...(v.labels.own ? { message_labels: v.labels.names } : {}),
    policy: withLoudQuiet(
      withTimers(
        withDelivery(
          withMessage(
            { ...withLifecycle(base.policy, v), snooze_durations_seconds: v.snooze_durations },
            v.message,
          ),
          v,
        ),
        v,
      ),
      v,
    ),
  };
}

/**
 * The errors of a refusal about single Destinations (/destination_entries/N/destination_id), by the Destination they
 * were sent for.
 */
function destinationErrors(
  errors: readonly ProblemError[],
  sent: readonly DestinationEntry[],
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const item of errors) {
    const id = destinationOfPointer(item.pointer, sent);
    if (id !== undefined && out[id] === undefined) {
      out[id] = item.code;
    }
  }
  return out;
}

/** The Destination a pointer /destination_entries/N/destination_id names among those sent, or undefined. */
function destinationOfPointer(
  pointer: string,
  sent: readonly DestinationEntry[],
): string | undefined {
  const match = /^\/destination_entries\/(\d+)(?:\/destination_id)?$/.exec(pointer);
  return match === null ? undefined : sent[Number(match[1])]?.destination_id;
}

function nameErrorText(t: TFunction, code: string | undefined): string {
  switch (code) {
    case "name_taken":
      return t("routes.errors.nameTaken");
    default:
      return fieldErrorText(t, code ?? "");
  }
}

function groupKeyErrorText(t: TFunction, code: string): string {
  switch (code) {
    case "duplicate":
      return t("routes.groupKey.duplicate");
    case "invalid_format":
      return t("routes.groupKey.invalid");
    default:
      return fieldErrorText(t, code);
  }
}

/** The error of the Group key in a refusal, under the pointer of a save or of a preview. */
function groupKeyError(t: TFunction, err: unknown): string | undefined {
  if (!isApiError(err)) {
    return undefined;
  }
  const item = err.errors?.find(
    (e) => e.pointer.startsWith("/group_key") || e.pointer.startsWith("/proposed_group_key"),
  );
  return item === undefined ? undefined : groupKeyErrorText(t, item.code);
}

/** A labelled read-only value of the editor without routes:write. */
function ReadOnlyField({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-sm font-medium">{label}</span>
      {children}
    </div>
  );
}

export interface RouteFormProps {
  /** The values the form starts from: the chosen profile's for a new Route, the stored Route's for an edit. */
  base: RouteInput;
  /** The stored Route of an edit. */
  route?: Route;
  routeKey?: QueryKey;
  onAdopt?: (fresh: Route) => void;
  readOnly?: boolean;
  submitLabel: string;
  save: (input: RouteInput) => Promise<unknown>;
  /** A newer version than the form's was read while the form had changes. */
  stale?: boolean;
  onReload?: () => void;
  /** Told whether the form has changes, so that a newer version replaces an untouched form. */
  onDirtyChange?: (dirty: boolean) => void;
  onCancel: () => void;
  /** Puts the focus on the name once the form shows, as after the choice of a profile. */
  autoFocus?: boolean;
}

export function RouteForm({
  base,
  route,
  routeKey,
  onAdopt,
  readOnly = false,
  submitLabel,
  save,
  stale,
  onReload,
  onDirtyChange,
  onCancel,
  autoFocus = false,
}: RouteFormProps) {
  const { t } = useTranslation();
  const isDefault = route?.is_default === true;
  const ready = useMessageProfilesReady();
  const canReadProfiles = useCan("message-profiles:read");
  const available = ready === true && canReadProfiles && route?.message_profile !== undefined;
  const [impact, setImpact] = useState<"assign_route" | "change_route_owner">();
  const [applied, setApplied] = useState(false);
  const [adoptionConflict, setAdoptionConflict] = useState(false);
  const [serverMatcherErrors, setServerMatcherErrors] = useState<Map<number, MatcherRowErrors>>(
    () => new Map(),
  );
  const [serverGroupKeyError, setServerGroupKeyError] = useState<string>();
  const [snoozeError, setSnoozeError] = useState<string>();
  const [loudEventsError, setLoudEventsError] = useState<string>();
  const [templateErrors, setTemplateErrors] = useState<
    Partial<Record<MessageTemplate, ProblemError[]>>
  >({});
  const [languageError, setLanguageError] = useState<string>();
  const [labelsError, setLabelsError] = useState<string>();
  const [serverDestinationErrors, setServerDestinationErrors] = useState<Record<string, string>>(
    {},
  );
  const [serverChainErrors, setServerChainErrors] = useState<Record<string, string>>({});
  const [unmatched, setUnmatched] = useState<string[]>([]);
  // A label name typed in the Group key field: Save and Preview take it as if it had been added.
  const [keyDraft, setKeyDraft] = useState("");
  // The Matcher rows a preview was asked with, so that its errors land on the rows they were sent from.
  const previewSent = useRef<MatcherRow[]>([]);
  const [defaultValues, setDefaultValues] = useState(() => formValues(base, route));
  // The computed default list as it was read; unknown for a new Route and once an own list was read.
  const [defaultLabels, setDefaultLabels] = useState<string[] | null>(() =>
    base.own_message_labels === false && base.message_labels !== undefined
      ? [...base.message_labels]
      : null,
  );
  const form = useForm<FormValues>({
    resolver: zodResolver(formSchema),
    defaultValues,
  });
  const rows = useWatch({ control: form.control, name: "matchers" });
  const groupKey = useWatch({ control: form.control, name: "group_key" });
  const owningTeamId = useWatch({ control: form.control, name: "owning_team_id" });
  const labels = useWatch({ control: form.control, name: "labels" });
  const [entries, deliverToTeams, runTeamChains, minimumSeverity] = useWatch({
    control: form.control,
    name: ["destination_entries", "deliver_to_teams", "run_team_chains", "minimum_severity"],
  });
  const organization = useGetOrganization();
  const teamLabel = organization.data?.team_label;
  const [
    ackTimeoutEnabled,
    ackTimeoutFirst,
    remindersEnabled,
    remindersFirst,
    remindersCap,
    autoUnacknowledge,
  ] = useWatch({
    control: form.control,
    name: [
      "ack_timeout_enabled",
      "ack_timeout_first_minutes",
      "reminders_enabled",
      "reminders_first_hours",
      "reminders_cap_hours",
      "auto_unacknowledge",
    ],
  });

  /**
   * Puts the errors of a refusal on the Matchers, by the rows the request was sent with, and on the Group key; returns
   * whether any landed there.
   */
  const applyFieldProblem = (err: unknown, sent: readonly MatcherRow[]): boolean => {
    const byRow = matcherErrors(err, sent);
    setServerMatcherErrors(byRow);
    const keyError = groupKeyError(t, err);
    setServerGroupKeyError(keyError);
    const first = [...byRow.entries()][0];
    if (first !== undefined) {
      const field = (["label", "op", "value"] as const).find((f) => first[1][f] !== undefined);
      document.getElementById(`${ID}-matchers-${first[0]}-${field ?? "label"}`)?.focus();
    } else if (keyError !== undefined) {
      document.getElementById(`${ID}-group-key`)?.focus();
    }
    return byRow.size > 0 || keyError !== undefined;
  };

  const submit = useMutation({
    mutationFn: ({ input }: { input: RouteInput; sent: MatcherRow[] }) => save(input),
    onMutate: () => {
      setUnmatched([]);
      setServerDestinationErrors({});
      setServerChainErrors({});
      setSnoozeError(undefined);
      setLoudEventsError(undefined);
      setTemplateErrors({});
      setLanguageError(undefined);
      setLabelsError(undefined);
      setServerMatcherErrors(new Map());
      setServerGroupKeyError(undefined);
    },
    onError: (err, { input, sent }) => {
      if (!isApiError(err)) {
        return;
      }
      if (err.status === 409 && err.code === "name_taken") {
        form.setError("name", { type: "name_taken", message: "name_taken" }, { shouldFocus: true });
        return;
      }
      applyFieldProblem(err, sent);
      const byDestination = destinationErrors(err.errors ?? [], input.destination_entries ?? []);
      setServerDestinationErrors(byDestination);
      const byChain: Record<string, string> = {};
      for (const item of err.errors ?? []) {
        const match = /^\/chain_entries\/(\d+)(?:\/chain_id)?$/.exec(item.pointer);
        const chainId =
          match?.[1] === undefined ? undefined : input.chain_entries?.[Number(match[1])]?.chain_id;
        if (chainId !== undefined && byChain[chainId] === undefined) {
          byChain[chainId] = item.code;
        }
      }
      setServerChainErrors(byChain);
      const rest: string[] = [];
      const byTemplate: Partial<Record<MessageTemplate, ProblemError[]>> = {};
      for (const item of err.errors ?? []) {
        const lifecycleField = LIFECYCLE_POINTERS[item.pointer];
        const deliveryField = DELIVERY_POINTERS[item.pointer];
        const timersField = TIMERS_POINTERS[item.pointer];
        const loudQuietField = LOUD_QUIET_POINTERS[item.pointer];
        const template = templateOfPointer(item.pointer);
        if (template !== undefined) {
          byTemplate[template] = [...(byTemplate[template] ?? []), item];
        } else if (item.pointer === LANGUAGE_POINTER) {
          setLanguageError(item.code);
        } else if (
          item.pointer === "/message_labels" ||
          item.pointer.startsWith("/message_labels/") ||
          item.pointer === "/own_message_labels"
        ) {
          setLabelsError((prev) => prev ?? item.code);
        } else if (item.pointer === "/name") {
          form.setError("name", { type: item.code, message: item.code }, { shouldFocus: true });
        } else if (item.pointer === "/minimum_severity") {
          form.setError(
            "minimum_severity",
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (item.pointer === "/owning_team_id") {
          form.setError(
            "owning_team_id",
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (lifecycleField !== undefined) {
          form.setError(
            lifecycleField,
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (deliveryField !== undefined) {
          form.setError(
            deliveryField,
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (timersField !== undefined) {
          form.setError(
            timersField,
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (loudQuietField !== undefined) {
          form.setError(
            loudQuietField,
            { type: item.code, message: item.code },
            { shouldFocus: true },
          );
        } else if (isLoudEventsPointer(item.pointer)) {
          setLoudEventsError((prev) => prev ?? item.code);
        } else if (
          destinationOfPointer(item.pointer, input.destination_entries ?? []) !== undefined
        ) {
          // Shown at the Destination it is about; the focus goes to the section's picker.
          document.getElementById(`${ID}-destinations-add`)?.focus();
        } else if (item.pointer.startsWith("/chain_entries")) {
          // Shown at the chain it is about; the focus goes to the section's picker.
          document.getElementById(`${ID}-chains-add`)?.focus();
        } else if (item.pointer === "/deliver_to_teams") {
          form.setError("deliver_to_teams", { type: item.code, message: item.code });
        } else if (item.pointer === "/run_team_chains") {
          form.setError("run_team_chains", { type: item.code, message: item.code });
        } else if (item.pointer === "/description") {
          form.setError("description", { type: item.code, message: item.code });
        } else if (item.pointer.startsWith(SNOOZE_POINTER)) {
          setSnoozeError(item.code);
        } else if (
          !item.pointer.startsWith("/matchers/") &&
          !item.pointer.startsWith("/group_key")
        ) {
          rest.push(item.code);
        }
      }
      setUnmatched(rest);
      setTemplateErrors(byTemplate);
      const failed = MESSAGE_TEMPLATES.find((name) => byTemplate[name] !== undefined);
      if (failed !== undefined && err.errors?.[0]?.pointer.startsWith("/policy/templates/")) {
        document.getElementById(`${ID}-message-${failed}-editor`)?.focus();
      }
    },
  });

  useEffect(() => {
    if (autoFocus && !readOnly) {
      form.setFocus("name");
    }
  }, [autoFocus, readOnly, form]);

  const { dirtyFields } = form.formState;
  const dirty = form.formState.isDirty || !!keyDraft || !!impact || adoptionConflict;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);

  const errors = form.formState.errors;
  const matcherErrorMap = new Map(serverMatcherErrors);
  rows.forEach((row, index) => {
    const code = errors.matchers?.[index]?.label?.message;
    if (code !== undefined) {
      matcherErrorMap.set(row.key, { ...matcherErrorMap.get(row.key), label: { code } });
    }
  });
  const fieldHandled =
    isApiError(submit.error) &&
    ((submit.error.status === 409 && submit.error.code === "name_taken") ||
      (Boolean(submit.error.errors?.length) && unmatched.length === 0));
  const showStale =
    adoptionConflict || (stale === true && !submit.isPending) || isStale(submit.error);
  const preview: PreviewQuery = {
    route_id: route?.id,
    matchers: isDefault ? undefined : matchersOf(rows),
    proposed_group_key: withDraft(groupKey, keyDraft),
  };
  const deliveryQuery = {
    ...preview,
    minimum_severity: minimumSeverity,
    destination_entries: entries,
    deliver_to_teams: deliverToTeams,
  };

  if (readOnly) {
    return (
      <div className="flex flex-col gap-6" data-testid="route-read-only">
        {route?.template_error && <TemplateErrorBanner state={route.template_error} />}
        <p className="text-sm text-muted-foreground">{t("routes.form.readOnly")}</p>
        <ReadOnlyField label={t("routes.fields.name")}>
          <span className="break-words" data-testid="route-name">
            {base.name}
          </span>
        </ReadOnlyField>
        {base.description ? (
          <ReadOnlyField label={t("routes.fields.description")}>
            <p className="text-sm break-words whitespace-pre-wrap">{base.description}</p>
          </ReadOnlyField>
        ) : null}
        <ReadOnlyField label={t("routes.fields.matchers")}>
          {isDefault ? (
            <p className="text-sm text-muted-foreground">{t("routes.form.defaultMatchers")}</p>
          ) : (
            <MatcherBuilder
              id={`${ID}-matchers`}
              rows={rows}
              onChange={() => {}}
              errors={new Map()}
              readOnly
            />
          )}
        </ReadOnlyField>
        <ReadOnlyField label={t("routes.severity.minimum")}>
          <span className="text-sm" data-testid="route-minimum-severity">
            {minimumSeverityName(t, base.minimum_severity ?? "none")}
          </span>
        </ReadOnlyField>
        <ReadOnlyField label={t("teams.owner.label")}>
          <span className="text-sm" data-testid="route-owner">
            {route?.owning_team?.name ?? t("teams.owner.none")}
          </span>
        </ReadOnlyField>
        <RouteChains
          id={`${ID}-chains`}
          value={chainRowsOf(base)}
          known={route?.chains}
          destinationCount={entriesOf(base).length}
          deliverToTeams={base.deliver_to_teams ?? false}
          readOnly
        />
        <div className="flex flex-col gap-1">
          <span id={`${ID}-group-key-title`} className="text-sm font-medium">
            {t("routes.fields.groupKey")}
          </span>
          <GroupKeyEditor
            id={`${ID}-group-key`}
            labelledBy={`${ID}-group-key-title`}
            value={base.group_key}
            onChange={() => {}}
            readOnly
          />
        </div>
        <RouteDestinations
          id={`${ID}-destinations`}
          value={entriesOf(base)}
          route={route}
          readOnly
        />
        {teamLabel !== undefined && (
          <RouteTeamsOption
            id={`${ID}-teams`}
            teamLabel={teamLabel}
            deliverToTeams={base.deliver_to_teams ?? false}
            runTeamChains={base.run_team_chains ?? true}
            readOnly
          />
        )}
        <RoutePolicyLifecycleReadOnly policy={base.policy} />
        <RoutePolicyDeliveryReadOnly policy={base.policy} />
        <RoutePolicySnoozeReadOnly durations={base.policy.snooze_durations_seconds} />
        <RoutePolicyTimersReadOnly policy={base.policy} />
        <RoutePolicyLoudQuietReadOnly id={`${ID}-loud-quiet`} policy={base.policy} />
        <RoutePolicyMessage
          id={`${ID}-message`}
          routeId={route?.id}
          profileAvailable={route?.message_profile !== undefined}
          value={messageValues(base.policy)}
          readOnly
          labels={{
            value: { own: base.own_message_labels ?? false, names: base.message_labels ?? [] },
            defaultNames: defaultLabels,
            unsaved: false,
          }}
        />
        <div>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("routes.form.back")}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-6"
      onSubmit={form.handleSubmit((v) => {
        if (adoptionConflict) return;
        if (available && v.owning_team_id !== defaultValues.owning_team_id) {
          setImpact("change_route_owner");
          return;
        }
        submit.mutate({ input: inputOf(base, v, keyDraft, isDefault), sent: sentRows(v.matchers) });
      })}
    >
      {impact && route && (
        <MessageProfileImpact
          change={
            impact === "assign_route"
              ? { action: impact, route_id: route.id }
              : { action: impact, route_id: route.id, owning_team_id: owningTeamId || null }
          }
          route={route}
          etag={route.etag}
          activeKey={routeKey}
          separate={impact === "change_route_owner"}
          close={() => setImpact(undefined)}
          onApplied={({ route: fresh, expectedRoute }) => {
            setImpact(undefined);
            setApplied(true);
            if (
              !fresh ||
              fresh.id !== route.id ||
              !expectedRoute?.after ||
              expectedRoute.id !== route.id ||
              expectedRoute.etag !== route.etag
            ) {
              setAdoptionConflict(true);
              return;
            }
            const { after, effect } = expectedRoute;
            const updated = formValues(fresh, fresh);
            // Impact carries the legacy column. Both form and GET project the
            // Labels block, so keep the saved projection unless reassigned.
            const reset = effect === "replace" || effect === "reset";
            const expectedProfile = reset
              ? { profile_id: after.profile_id }
              : route.message_profile;
            const expected = {
              ...defaultValues,
              owning_team_id: after.owning_team_id ?? "",
              labels: reset ? { own: false, names: [] } : defaultValues.labels,
            };
            if (
              fresh.message_profile?.profile_id !== after.profile_id ||
              hashKey([fresh.message_profile]) !== hashKey([expectedProfile]) ||
              fresh.own_message_labels !== (after.message_labels !== undefined) ||
              fresh.own_message_layout !== (after.message_layout !== undefined) ||
              (!reset && hashKey([fresh.message_layout]) !== hashKey([route.message_layout])) ||
              hashKey([inputOf(base, expected, "", isDefault)]) !==
                hashKey([inputOf(fresh, updated, "", isDefault)])
            ) {
              setAdoptionConflict(true);
              return;
            }
            submit.reset();
            setDefaultValues(updated);
            setDefaultLabels(fresh.own_message_labels ? null : [...fresh.message_labels]);
            // keepDirtyValues merges array indices, which could reintroduce
            // removed labels. Restore this editor's complete value as one field.
            const draftLabels = form.getValues("labels");
            const nextLabels = sameLabels(draftLabels, defaultValues.labels)
              ? updated.labels
              : { own: draftLabels.own, names: [...draftLabels.names] };
            form.reset(updated, { keepDirtyValues: Object.keys(dirtyFields).length > 0 });
            form.setValue("owning_team_id", updated.owning_team_id, { shouldDirty: true });
            form.setValue("labels", nextLabels, { shouldDirty: true });
            onAdopt?.(fresh);
          }}
        />
      )}
      {route?.template_error && <TemplateErrorBanner state={route.template_error} />}
      <div className="flex flex-col gap-2">
        <Label htmlFor={`${ID}-name`}>{t("routes.fields.name")}</Label>
        <Input
          id={`${ID}-name`}
          autoComplete="off"
          spellCheck={false}
          maxLength={NAME_MAX}
          className="max-w-md"
          aria-invalid={errors.name !== undefined}
          aria-describedby={errors.name ? `${ID}-name-error` : undefined}
          {...form.register("name")}
        />
        {errors.name && (
          <p id={`${ID}-name-error`} className="text-sm text-destructive">
            {nameErrorText(t, errors.name.message)}
          </p>
        )}
      </div>
      <div className="flex flex-col gap-2">
        <Label htmlFor={`${ID}-description`}>{t("routes.fields.description")}</Label>
        <textarea
          id={`${ID}-description`}
          rows={2}
          className="w-full max-w-md min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-1.5 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive dark:bg-input/30"
          aria-invalid={errors.description !== undefined}
          aria-describedby={errors.description ? `${ID}-description-error` : undefined}
          {...form.register("description")}
        />
        {errors.description && (
          <p id={`${ID}-description-error`} className="text-sm text-destructive">
            {fieldErrorText(t, errors.description.message ?? "")}
          </p>
        )}
      </div>
      <fieldset
        className="flex min-w-0 flex-col gap-2"
        aria-labelledby={`${ID}-matchers-title`}
        aria-describedby={`${ID}-matchers-hint`}
      >
        <legend className="mb-2 flex flex-wrap items-baseline gap-x-2 text-sm font-medium">
          <span id={`${ID}-matchers-title`}>{t("routes.fields.matchers")}</span>
          <DocsLink to="field.matchers" kind="learn_more" about={t("docs.fields.matchers")} />
        </legend>
        <p id={`${ID}-matchers-hint`} className="text-sm text-muted-foreground">
          {isDefault ? t("routes.form.defaultMatchers") : t("routes.matchers.hint")}
        </p>
        {!isDefault && (
          <Controller
            control={form.control}
            name="matchers"
            render={({ field }) => (
              <MatcherBuilder
                id={`${ID}-matchers`}
                rows={field.value}
                errors={matcherErrorMap}
                onChange={(next: MatcherRow[]) => {
                  // Errors of the form are shown by position: a removed row would leave them on the row after it.
                  if (next.length < field.value.length) {
                    form.clearErrors("matchers");
                  }
                  // A row that changes loses the server's error, which was about its old value.
                  setServerMatcherErrors((prev) => {
                    const kept = new Map(prev);
                    for (const row of next) {
                      const old = field.value.find((r) => r.key === row.key);
                      if (old !== undefined && old !== row) {
                        kept.delete(row.key);
                      }
                    }
                    return kept;
                  });
                  field.onChange(next);
                }}
              />
            )}
          />
        )}
      </fieldset>
      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-2">
          <div className="flex flex-wrap items-baseline gap-x-2">
            <Label id={`${ID}-group-key-title`} htmlFor={`${ID}-group-key`}>
              {t("routes.fields.groupKey")}
            </Label>
            <DocsLink to="field.group_key" kind="learn_more" about={t("docs.fields.groupKey")} />
          </div>
          <Controller
            control={form.control}
            name="group_key"
            render={({ field }) => (
              <GroupKeyEditor
                id={`${ID}-group-key`}
                labelledBy={`${ID}-group-key-title`}
                value={field.value}
                error={serverGroupKeyError}
                draft={keyDraft}
                onDraftChange={setKeyDraft}
                onChange={(next) => {
                  setServerGroupKeyError(undefined);
                  field.onChange(next);
                }}
                sharedKeyHint={
                  teamLabel === undefined ? null : (
                    <SharedKeyHint
                      teamLabel={teamLabel}
                      groupKey={withDraft(field.value, keyDraft)}
                      deliverToTeams={deliverToTeams}
                      onAdd={() => {
                        setServerGroupKeyError(undefined);
                        field.onChange(withDraft(field.value, teamLabel));
                        document.getElementById(`${ID}-group-key`)?.focus();
                      }}
                    />
                  )
                }
              />
            )}
          />
        </div>
        <GroupKeyPreviewPanel
          query={preview}
          currentKey={route?.group_key}
          onProblem={(err) => {
            if (err === null) {
              previewSent.current = sentRows(form.getValues("matchers"));
              setServerMatcherErrors(new Map());
              setServerGroupKeyError(undefined);
            } else {
              applyFieldProblem(err, previewSent.current);
            }
          }}
        />
      </div>
      <Controller
        control={form.control}
        name="destination_entries"
        render={({ field }) => {
          const own: Record<string, string> = {};
          field.value.forEach((entry, index) => {
            const code = errors.destination_entries?.[index]?.destination_id?.message;
            if (code !== undefined && own[entry.destination_id] === undefined) {
              own[entry.destination_id] = code;
            }
          });
          return (
            <div className="flex min-w-0 flex-col gap-3">
              <RouteDestinations
                id={`${ID}-destinations`}
                value={field.value}
                route={route}
                errors={{ ...own, ...serverDestinationErrors }}
                onChange={(next) => {
                  form.clearErrors("destination_entries");
                  setServerDestinationErrors((prev) =>
                    Object.fromEntries(
                      Object.entries(prev).filter(([id]) =>
                        next.some((e) => e.destination_id === id),
                      ),
                    ),
                  );
                  field.onChange(next);
                }}
              />
              {errors.destination_entries?.message !== undefined && (
                <p className="text-sm text-destructive" role="alert">
                  {fieldErrorText(t, errors.destination_entries.message)}
                </p>
              )}
            </div>
          );
        }}
      />
      {teamLabel === undefined ? (
        <p
          className={
            organization.isError ? "text-sm text-destructive" : "text-sm text-muted-foreground"
          }
          role={organization.isError ? "alert" : "status"}
        >
          {organization.isError ? problemText(t, organization.error) : t("common.loading")}
        </p>
      ) : (
        <RouteTeamsOption
          id={`${ID}-teams`}
          teamLabel={teamLabel}
          deliverToTeams={deliverToTeams}
          runTeamChains={runTeamChains}
          onDeliverToTeamsChange={(next) =>
            form.setValue("deliver_to_teams", next, { shouldDirty: true })
          }
          onRunTeamChainsChange={(next) =>
            form.setValue("run_team_chains", next, { shouldDirty: true })
          }
          errors={{
            deliverToTeams:
              errors.deliver_to_teams?.message === undefined
                ? undefined
                : fieldErrorText(t, errors.deliver_to_teams.message),
            runTeamChains:
              errors.run_team_chains?.message === undefined
                ? undefined
                : fieldErrorText(t, errors.run_team_chains.message),
          }}
        />
      )}
      <RouteSeverityAndOwner
        id={`${ID}-severity`}
        minimumSeverity={form.register("minimum_severity")}
        error={errors.minimum_severity?.message}
        chains={
          <Controller
            control={form.control}
            name="chain_entries"
            render={({ field }) => (
              <RouteChains
                id={`${ID}-chains`}
                value={field.value}
                known={route?.chains}
                destinationCount={entries.length}
                deliverToTeams={deliverToTeams}
                errors={serverChainErrors}
                onChange={(next) => {
                  setServerChainErrors((prev) =>
                    Object.fromEntries(
                      Object.entries(prev).filter(([chainId]) =>
                        next.some((e) => e.chain_id === chainId),
                      ),
                    ),
                  );
                  field.onChange(next);
                }}
              />
            )}
          />
        }
        owningTeam={{
          value: owningTeamId,
          current: route?.owning_team,
          error: errors.owning_team_id?.message,
          onChange: (next) => form.setValue("owning_team_id", next, { shouldDirty: true }),
        }}
      />
      {available && (
        <>
          <Button
            className="max-w-full self-start whitespace-normal"
            type="button"
            variant="outline"
            disabled={submit.isPending || dirty || stale}
            onClick={() => setImpact("assign_route")}
          >
            {t("profileImpact.assign")}
          </Button>
          {applied && <p role="status">{t("profileImpact.applied")}</p>}
        </>
      )}
      <RouteDeliveryPreview
        query={deliveryQuery}
        enabled={route !== undefined || (deliveryQuery.matchers ?? []).length > 0}
        teamLabel={teamLabel}
      />
      <RoutePolicyLifecycle
        id={`${ID}-lifecycle`}
        reopenWindow={form.register("reopen_window_minutes", { valueAsNumber: true })}
        gracePeriod={form.register("grace_period_minutes", { valueAsNumber: true })}
        urgentRise={form.register("urgent_rise_removes_ack")}
        errors={{
          reopen_window_minutes: errors.reopen_window_minutes?.message,
          grace_period_minutes: errors.grace_period_minutes?.message,
          urgent_rise_removes_ack: errors.urgent_rise_removes_ack?.message,
        }}
      />
      <RoutePolicyDelivery
        id={`${ID}-delivery`}
        batchingWindow={form.register("thread_batching_window_seconds", { valueAsNumber: true })}
        threshold={form.register("storm_threshold", { valueAsNumber: true })}
        errors={{
          thread_batching_window_seconds: errors.thread_batching_window_seconds?.message,
          storm_threshold: errors.storm_threshold?.message,
        }}
      />
      <Controller
        control={form.control}
        name="snooze_durations"
        render={({ field }) => (
          <RoutePolicySnooze
            id={`${ID}-snooze`}
            value={field.value}
            onChange={(next) => {
              setSnoozeError(undefined);
              field.onChange(next);
            }}
            error={snoozeError}
          />
        )}
      />
      <RoutePolicyTimers
        id={`${ID}-timers`}
        fields={{
          ackEnabled: form.register(
            "ack_timeout_enabled",
            ticksAckTimeout(() => form.setValue("loud_ack_timeout", true, { shouldDirty: true })),
          ),
          ackFirst: form.register("ack_timeout_first_minutes", { valueAsNumber: true }),
          remindersEnabled: form.register("reminders_enabled"),
          remindersFirst: form.register("reminders_first_hours", { valueAsNumber: true }),
          remindersCap: form.register("reminders_cap_hours", { valueAsNumber: true }),
          autoUnacknowledge: form.register("auto_unacknowledge"),
        }}
        values={{
          ack_timeout_enabled: ackTimeoutEnabled,
          ack_timeout_first_minutes: ackTimeoutFirst,
          reminders_enabled: remindersEnabled,
          reminders_first_hours: remindersFirst,
          reminders_cap_hours: remindersCap,
          auto_unacknowledge: autoUnacknowledge,
        }}
        errors={{
          ack_timeout_first_minutes: errors.ack_timeout_first_minutes?.message,
          reminders_first_hours: errors.reminders_first_hours?.message,
          reminders_cap_hours: errors.reminders_cap_hours?.message,
          ack_timeout_enabled: errors.ack_timeout_enabled?.message,
          reminders_enabled: errors.reminders_enabled?.message,
          auto_unacknowledge: errors.auto_unacknowledge?.message,
        }}
      />
      <RoutePolicyLoudQuiet
        id={`${ID}-loud-quiet`}
        register={(name) => form.register(name)}
        ackTimeoutEnabled={ackTimeoutEnabled}
        errors={{
          loud_events: loudEventsError,
          new_alerts_remove_ack: errors.new_alerts_remove_ack?.message,
        }}
      />
      <Controller
        control={form.control}
        name="message"
        render={({ field }) => (
          <RoutePolicyMessage
            id={`${ID}-message`}
            routeId={route?.id}
            profileAvailable={route?.message_profile !== undefined}
            value={field.value}
            errors={templateErrors}
            languageError={languageError}
            labels={{
              value: labels,
              defaultNames: defaultLabels,
              error: labelsError ?? errors.labels?.names?.message ?? errors.labels?.message,
              unsaved: !sameLabels(labels, defaultValues.labels),
              onChange: (next) => {
                setLabelsError(undefined);
                form.setValue("labels", next, { shouldDirty: true });
              },
            }}
            onChange={(next) => {
              // A template that changes loses the error of the save, which was about its old text.
              setTemplateErrors((prev) => {
                const kept = { ...prev };
                for (const name of MESSAGE_TEMPLATES) {
                  if (next.templates[name] !== field.value.templates[name]) {
                    delete kept[name];
                  }
                }
                return kept;
              });
              if (next.language !== field.value.language) {
                setLanguageError(undefined);
              }
              field.onChange(next);
            }}
          />
        )}
      />
      {showStale && (
        <Alert variant="destructive">
          <AlertDescription className="flex flex-wrap items-center gap-3 text-current">
            <span>
              {isStale(submit.error)
                ? t("routes.errors.stale")
                : t("routes.errors.changedElsewhere")}
            </span>
            {onReload && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  submit.reset();
                  onReload();
                }}
              >
                {t("common.reload")}
              </Button>
            )}
          </AlertDescription>
        </Alert>
      )}
      {submit.isError && !fieldHandled && !isStale(submit.error) && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">
            {unmatched.length > 0
              ? unmatched.map((code) => fieldErrorText(t, code)).join(" ")
              : problemText(t, submit.error)}
          </AlertDescription>
        </Alert>
      )}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={submit.isPending || adoptionConflict}>
          {submitLabel}
        </Button>
        <Button type="button" variant="outline" onClick={onCancel}>
          {t("common.cancel")}
        </Button>
      </div>
    </form>
  );
}
