// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The filters of the Alert Group list (C-09.FR-13, C-10.FR-13, C-13.FR-12, C-17.FR-3): Route and Integration (several
// of each), Severity level, Urgent, resolved by a person or by the system with its reason, Reopened, the Owner, the
// Assignee (C-32.FR-18), "Unclaimed", "Snoozed with no end", "Delivery problem", "Kept back" (C-34.FR-20), "Attached" —
// all, only attached or none attached (C-37.FR-13) —, the Team (C-25.FR-2) and label Matchers; on a desktop also the
// label columns. All combine, and all live in the URL. The pickers are native selects (D250); a picker that takes
// several values adds each chosen one as a chip that removes it again. The "Unclaimed" quick filter beside the list sets
// the same value.

import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { XIcon } from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import {
  getAlertGroupCounts,
  getGetAlertGroupCountsQueryKey,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import { useListIntegrations } from "../api/gen/endpoints/integrations/integrations";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import { ResolveReason, ResolverKind, SeverityLevel } from "../api/gen/model";
import {
  ASSIGNEE_ME,
  type AlertGroupSearch,
  FILTER_KEYS,
  activeFilterCount,
  compact,
  countParams,
} from "../lib/alert-group-search";
import { useCan } from "./app-shell";
import { reasonLabel, severityLabel } from "./integration-alerts";
import { LabelColumnsPicker } from "./label-columns-picker";
import { LabelMatchersInput } from "./label-matchers-input";
import { OwnerFilter, UserFilter } from "./owner-filter";
import { MY_TEAMS, TeamFilter } from "./team-filter";
import { Button } from "./ui/button";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

/** A choice of a picker: its value and what it shows. */
export interface Choice {
  value: string;
  label: string;
}

/** A picker of several values: a native select adds one, a chip removes it; the statistics page uses it too. */
export function MultiPicker({
  label,
  placeholder,
  choices,
  value,
  onChange,
  testId,
}: {
  label: string;
  placeholder: string;
  choices: readonly Choice[];
  value: readonly string[];
  onChange: (next: string[]) => void;
  testId: string;
}) {
  const { t } = useTranslation();
  const id = useId();
  const rest = choices.filter((c) => !value.includes(c.value));
  const labelOf = (v: string) => choices.find((c) => c.value === v)?.label ?? v;
  return (
    <div className="flex min-w-0 flex-col gap-1.5" data-testid={testId}>
      <Label htmlFor={id}>{label}</Label>
      {value.length > 0 && (
        <ul
          className="flex flex-wrap gap-1.5"
          aria-label={t("alertGroups.filters.chosen", { label })}
        >
          {value.map((v) => (
            <li
              key={v}
              className="inline-flex max-w-full items-center gap-0.5 rounded-md border bg-muted py-0.5 pr-0.5 pl-2 text-xs"
            >
              <span className="min-w-0 wrap-anywhere">{labelOf(v)}</span>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t("alertGroups.filters.remove", { value: labelOf(v) })}
                onClick={() => onChange(value.filter((x) => x !== v))}
              >
                <XIcon aria-hidden="true" />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <NativeSelect
        id={id}
        className="w-full"
        value=""
        disabled={rest.length === 0}
        onChange={(e) => {
          if (e.target.value !== "") {
            onChange([...value, e.target.value]);
          }
        }}
      >
        <NativeSelectOption value="">{placeholder}</NativeSelectOption>
        {rest.map((c) => (
          <NativeSelectOption key={c.value} value={c.value}>
            {c.label}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </div>
  );
}

/** A picker of one value or none ("any"), as a native select. */
export function OnePicker<T extends string>({
  label,
  choices,
  value,
  onChange,
}: {
  label: string;
  choices: readonly { value: T | ""; label: string }[];
  value: T | undefined;
  onChange: (next: T | undefined) => void;
}) {
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <NativeSelect
        id={id}
        className="w-full"
        value={value ?? ""}
        onChange={(e) => {
          const next = choices.find((c) => c.value === e.target.value)?.value;
          onChange(next === "" || next === undefined ? undefined : next);
        }}
      >
        {choices.map((c) => (
          <NativeSelectOption key={c.value} value={c.value}>
            {c.label}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </div>
  );
}

/** A filter of a boolean as a native select: any, yes or no. */
export function flag(value: boolean | undefined): "yes" | "no" | undefined {
  return value === undefined ? undefined : value ? "yes" : "no";
}

export function fromFlag(value: "yes" | "no" | undefined): boolean | undefined {
  return value === undefined ? undefined : value === "yes";
}

export function severityChoices(t: TFunction): Choice[] {
  return Object.values(SeverityLevel).map((level) => ({
    value: level,
    label: severityLabel(t, level),
  }));
}

/**
 * The Assignee filter (C-32.FR-18): anyone, "me" (assignee=me) or a User of the directory, sent as the User's public_id.
 * Only the open Alert Groups where that User is an Assignee are listed.
 */
export function AssigneeFilter({
  value,
  onChange,
}: {
  value: string | undefined;
  onChange: (next: string | undefined) => void;
}) {
  const { t } = useTranslation();
  return (
    <UserFilter
      value={value}
      onChange={onChange}
      label={t("alertGroups.filters.assignee")}
      searchLabel={t("alertGroups.filters.assigneeSearch")}
      specials={[{ value: ASSIGNEE_ME, label: t("alertGroups.filters.me") }]}
      testId="filter-assignee"
    />
  );
}

export interface AlertGroupFiltersProps {
  search: AlertGroupSearch;
  onChange: (patch: Partial<AlertGroupSearch>) => void;
  /** The error of the list, shown under the label Matchers when it is about them. */
  problem?: unknown;
  /** Shows the label columns, which only the desktop table has. */
  showColumns?: boolean;
}

export function AlertGroupFilters({
  search,
  onChange,
  problem,
  showColumns = false,
}: AlertGroupFiltersProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const canRoutes = useCan("routes:read");
  const canIntegrations = useCan("integrations:read");
  const routes = useListRoutes(undefined, { query: { enabled: canRoutes } });
  const integrations = useListIntegrations({ limit: 500 }, { query: { enabled: canIntegrations } });
  const id = useId();

  // New Matchers are checked by the server first, through the counts the list reads anyway; a refused one leaves the
  // URL, and the rows, as they were, and the field shows why.
  const applyMatchers = async (next: string[]) => {
    const params = compact(countParams({ ...search, label: next }, Date.now()));
    await queryClient.fetchQuery({
      queryKey: getGetAlertGroupCountsQueryKey(params),
      queryFn: ({ signal }) => getAlertGroupCounts(params, { signal }),
    });
    onChange({ label: next.length > 0 ? next : undefined });
  };

  const reasons = Object.values(ResolveReason);
  return (
    <div className="flex min-w-0 flex-col gap-4" data-testid="alert-group-filters">
      {(canRoutes || search.route !== undefined) && (
        <MultiPicker
          testId="filter-route"
          label={t("alertGroups.filters.route")}
          placeholder={t("alertGroups.filters.addRoute")}
          choices={(routes.data?.items ?? []).map((r) => ({ value: r.id, label: r.name }))}
          value={search.route ?? []}
          onChange={(next) => onChange({ route: next.length > 0 ? next : undefined })}
        />
      )}
      {(canIntegrations || search.integration !== undefined) && (
        <MultiPicker
          testId="filter-integration"
          label={t("alertGroups.filters.integration")}
          placeholder={t("alertGroups.filters.addIntegration")}
          choices={(integrations.data?.items ?? []).map((i) => ({ value: i.id, label: i.name }))}
          value={search.integration ?? []}
          onChange={(next) => onChange({ integration: next.length > 0 ? next : undefined })}
        />
      )}
      <MultiPicker
        testId="filter-severity"
        label={t("alertGroups.filters.severity")}
        placeholder={t("alertGroups.filters.addSeverity")}
        choices={severityChoices(t)}
        value={search.severity ?? []}
        onChange={(next) =>
          onChange({
            severity:
              next.length > 0
                ? Object.values(SeverityLevel).filter((l) => next.includes(l))
                : undefined,
          })
        }
      />
      <OnePicker
        label={t("alertGroups.filters.urgent")}
        choices={[
          { value: "", label: t("alertGroups.filters.any") },
          { value: "yes", label: t("alertGroups.filters.urgentOnly") },
          { value: "no", label: t("alertGroups.filters.notUrgent") },
        ]}
        value={flag(search.urgent)}
        onChange={(next) => onChange({ urgent: fromFlag(next) })}
      />
      <OnePicker
        label={t("alertGroups.filters.resolvedBy")}
        choices={[
          { value: "", label: t("alertGroups.filters.anyone") },
          { value: ResolverKind.user, label: t("alertGroups.filters.byPerson") },
          { value: ResolverKind.system, label: t("alertGroups.filters.bySystem") },
        ]}
        value={search.resolved_by}
        onChange={(next) =>
          onChange({
            resolved_by: next,
            resolve_reason: next === "system" ? search.resolve_reason : undefined,
          })
        }
      />
      {search.resolved_by === "system" && (
        <OnePicker
          label={t("alertGroups.filters.reason")}
          choices={[
            { value: "", label: t("alertGroups.filters.anyReason") },
            ...reasons.map((r) => ({ value: r, label: reasonLabel(t, r) })),
          ]}
          value={search.resolve_reason}
          onChange={(next) => onChange({ resolve_reason: next })}
        />
      )}
      <OnePicker
        label={t("alertGroups.filters.reopened")}
        choices={[
          { value: "", label: t("alertGroups.filters.any") },
          { value: "yes", label: t("alertGroups.filters.reopenedOnly") },
          { value: "no", label: t("alertGroups.filters.neverReopened") },
        ]}
        value={flag(search.reopened)}
        onChange={(next) => onChange({ reopened: fromFlag(next) })}
      />
      <OwnerFilter value={search.owner} onChange={(owner) => onChange({ owner })} />
      <AssigneeFilter value={search.assignee} onChange={(assignee) => onChange({ assignee })} />
      <TeamFilter value={search.team} onChange={(team) => onChange({ team })} />
      <div className="flex items-start gap-2">
        <input
          id={`${id}-unclaimed`}
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          checked={search.unclaimed === true}
          aria-describedby={`${id}-unclaimed-hint`}
          onChange={(e) => onChange({ unclaimed: e.target.checked ? true : undefined })}
        />
        <div className="flex min-w-0 flex-col gap-0.5">
          <Label htmlFor={`${id}-unclaimed`} className="leading-snug">
            {t("alertGroups.filters.unclaimed")}
          </Label>
          <p id={`${id}-unclaimed-hint`} className="text-xs text-muted-foreground">
            {t("alertGroups.filters.unclaimedHint")}
          </p>
        </div>
      </div>
      <div className="flex items-start gap-2">
        <input
          id={`${id}-no-end`}
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          checked={search.snoozed_no_end === true}
          onChange={(e) => onChange({ snoozed_no_end: e.target.checked ? true : undefined })}
        />
        <Label htmlFor={`${id}-no-end`} className="leading-snug">
          {t("alertGroups.filters.snoozedNoEnd")}
        </Label>
      </div>
      <div className="flex items-start gap-2">
        <input
          id={`${id}-delivery-problem`}
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          checked={search.delivery_problem === true}
          aria-describedby={`${id}-delivery-problem-hint`}
          onChange={(e) => onChange({ delivery_problem: e.target.checked ? true : undefined })}
        />
        <div className="flex min-w-0 flex-col gap-0.5">
          <Label htmlFor={`${id}-delivery-problem`} className="leading-snug">
            {t("alertGroups.filters.deliveryProblem")}
          </Label>
          <p id={`${id}-delivery-problem-hint`} className="text-xs text-muted-foreground">
            {t("alertGroups.filters.deliveryProblemHint")}
          </p>
        </div>
      </div>
      <div className="flex items-start gap-2">
        <input
          id={`${id}-kept-back`}
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          checked={search.kept_back === true}
          onChange={(e) => onChange({ kept_back: e.target.checked ? true : undefined })}
        />
        <Label htmlFor={`${id}-kept-back`} className="leading-snug">
          {t("alertGroups.filters.keptBack")}
        </Label>
      </div>
      <OnePicker
        label={t("alertGroups.filters.attached")}
        choices={[
          { value: "", label: t("alertGroups.filters.attachedAll") },
          { value: "only", label: t("alertGroups.filters.attachedOnly") },
          { value: "none", label: t("alertGroups.filters.attachedNone") },
        ]}
        value={search.attached}
        onChange={(attached) => onChange({ attached })}
      />
      <LabelMatchersInput
        id={`${id}-matchers`}
        value={search.label ?? []}
        onChange={applyMatchers}
        problem={problem}
      />
      {showColumns && (
        <LabelColumnsPicker
          value={search.columns ?? []}
          onChange={(next) => onChange({ columns: next.length > 0 ? next : undefined })}
        />
      )}
      {activeFilterCount(search) > 0 && (
        <div>
          <Button
            variant="outline"
            onClick={() => onChange(Object.fromEntries(FILTER_KEYS.map((k) => [k, undefined])))}
          >
            {t("alertGroups.filters.clear")}
          </Button>
        </div>
      )}
    </div>
  );
}

/** The "Unclaimed" quick filter beside the list (C-17.FR-3): the Alert Groups still firing after every notice. */
export function UnclaimedToggle({
  value,
  onChange,
}: {
  value: true | undefined;
  onChange: (next: true | undefined) => void;
}) {
  const { t } = useTranslation();
  const on = value === true;
  return (
    <Button
      variant={on ? "default" : "outline"}
      aria-pressed={on}
      onClick={() => onChange(on ? undefined : true)}
      data-testid="filter-unclaimed"
    >
      {t("alertGroups.filters.unclaimed")}
    </Button>
  );
}

/** The "My Teams" quick filter beside the list (C-25.FR-2): the Alert Groups of the Teams of the signed-in User. */
export function MyTeamsToggle({
  value,
  onChange,
}: {
  value: string | undefined;
  onChange: (next: string | undefined) => void;
}) {
  const { t } = useTranslation();
  const on = value === MY_TEAMS;
  return (
    <Button
      variant={on ? "default" : "outline"}
      aria-pressed={on}
      onClick={() => onChange(on ? undefined : MY_TEAMS)}
      data-testid="filter-my-teams"
    >
      {t("teams.filter.mine")}
    </Button>
  );
}
