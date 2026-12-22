// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// One Notification rule in the editor of whole sequences (C-41.FR-2 to FR-4): its actions in order, each with its kind
// — "Mention in the Thread", "Call through a Notification gateway" with "Call through" and the gateway when there is a
// choice, "Wait" with its minutes —, the buttons "Move up", "Move down", "Remove" and "Add action" after it, which work
// from the keyboard and at phone width, and its problems and warnings at the row. Actions without a wait between them
// are one moment and are marked as such. A call is offered only through a gateway at which the owner has a confirmed
// contact; the other gateways are listed as unavailable with their reason. "Add action" is unavailable at 10 actions.
// Dragging is not offered.

import type { TFunction } from "i18next";
import { ArrowDownIcon, ArrowUpIcon, PlusIcon, TriangleAlertIcon, XIcon } from "lucide-react";
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

import type { EntityRef } from "../api/gen/model";
import {
  ACTION_KINDS,
  type ActionDraft,
  type ActionKind,
  type ActionProblem,
  MAX_ACTIONS,
  MAX_WAIT_MINUTES,
  MIN_WAIT_MINUTES,
  type RuleCheck,
  type RuleProblem,
  addAfter,
  changeAction,
  changeKind,
  mergeWaits,
  momentsOf,
  move,
  newAction,
  removeAt,
  waitMinutes,
} from "../lib/notification-rule-editor";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

/** The name of an action's kind. */
export function kindText(t: TFunction, kind: ActionKind): string {
  switch (kind) {
    case "call":
      return t("notificationRules.editor.kinds.call");
    case "wait":
      return t("notificationRules.editor.kinds.wait");
    case "mention":
      return t("notificationRules.editor.kinds.mention");
    default:
      return kind;
  }
}

/** The moment of a Page an action happens at: "At once" or "After N min". */
export function momentText(t: TFunction, minutes: number): string {
  return minutes === 0
    ? t("notificationRules.editor.atOnce")
    : t("notificationRules.editor.after", { minutes });
}

/** The text of a problem at an action; noContact is the owner's text for a gateway without a confirmed contact. */
export function actionProblemText(t: TFunction, problem: ActionProblem, noContact: string): string {
  switch (problem) {
    case "wait_range":
      return t("notificationRules.editor.problems.waitRange");
    case "gateway_required":
      return t("gatewayUnavailable.title");
    case "gateway_choice":
      return t("fieldErrors.required");
    case "gateway_deleted":
      return t("notificationRules.editor.unavailable", {
        reason: t("notificationRules.editor.reasons.gatewayDeleted"),
      });
    case "contact_required":
      return noContact;
    default:
      return t("fieldErrors.invalid");
  }
}

/** The text of a problem at a rule. */
export function ruleProblemText(t: TFunction, problem: RuleProblem): string {
  switch (problem) {
    case "too_many":
      return t("notificationRules.editor.problems.tooMany");
    case "needs_page":
      return t("notificationRules.editor.problems.needsPage");
    default:
      return t("fieldErrors.invalid");
  }
}

export interface RuleListProps {
  /** The prefix of the ids of the controls. */
  id: string;
  actions: readonly ActionDraft[];
  check: RuleCheck;
  /** The problems the server found, at the rule and at the actions by their keys. */
  serverProblems: { rule: readonly RuleProblem[]; actions: ReadonlyMap<string, ActionProblem[]> };
  /** The Notification gateways that exist. */
  gateways: readonly EntityRef[];
  /** The names of the gateways the actions name, deleted ones included. */
  names: ReadonlyMap<string, string>;
  /** The gateways at which the owner has a confirmed contact; null for an owner without contacts. */
  callable: ReadonlySet<string> | null;
  /** The owner's text for a gateway without a confirmed contact. */
  noContact: string;
  disabled: boolean;
  onChange: (next: ActionDraft[]) => void;
}

function unique<T>(items: readonly T[]): T[] {
  return [...new Set(items)];
}

/** The actions of one rule, with the buttons that change them. */
export function NotificationRuleList({
  id,
  actions,
  check,
  serverProblems,
  gateways,
  names,
  callable,
  noContact,
  disabled,
  onChange,
}: RuleListProps) {
  const { t } = useTranslation();
  // The control to focus once the change re-renders the list: the moved action's button, the new action's kind.
  const focusNext = useRef<string[] | null>(null);
  useEffect(() => {
    const ids = focusNext.current;
    if (ids === null) {
      return;
    }
    focusNext.current = null;
    for (const target of ids) {
      const el = document.getElementById(target);
      if (el !== null && !el.hasAttribute("disabled")) {
        el.focus();
        return;
      }
    }
  });
  const full = actions.length >= MAX_ACTIONS;
  const canCall = (gatewayId: string) => callable === null || callable.has(gatewayId);
  const callableIds = gateways.filter((g) => canCall(g.id));
  const momentOf = new Map<number, { minutes: number; first: boolean; together: boolean }>();
  for (const m of momentsOf(actions)) {
    const together = m.actions.length > 1;
    for (let j = 0; j < m.actions.length; j++) {
      momentOf.set(m.first + j, { minutes: m.minutes, first: j === 0, together });
    }
  }
  const control = (key: string, name: string) => `${id}-${key}-${name}`;
  const ruleProblems = unique([...check.problems, ...serverProblems.rule]);
  const callUnavailable =
    gateways.length === 0
      ? t("gatewayUnavailable.title")
      : callableIds.length === 0
        ? noContact
        : null;
  const deleted = t("notificationRules.editor.unavailable", {
    reason: t("notificationRules.editor.reasons.gatewayDeleted"),
  });
  const unavailableOption = (name: string, reason: string) =>
    t("notificationRules.editor.optionUnavailable", { name, reason });
  // The gateways a call may name: those that exist, those without a contact unavailable, and its own if deleted.
  const choicesOf = (action: ActionDraft) => {
    const out = gateways.map((g) => ({
      id: g.id,
      text: canCall(g.id) ? g.name : unavailableOption(g.name, noContact),
      off: !canCall(g.id),
    }));
    if (action.gatewayId !== "" && !gateways.some((g) => g.id === action.gatewayId)) {
      const name = names.get(action.gatewayId) ?? action.gatewayId;
      out.push({ id: action.gatewayId, text: unavailableOption(name, deleted), off: true });
    }
    return out;
  };

  const add = (index: number) => {
    const action = newAction("mention");
    focusNext.current = [control(action.key, "kind")];
    onChange(addAfter(actions, index, action));
  };

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {actions.length > 0 && (
        <ol className="flex min-w-0 flex-col gap-2" data-testid="rule-actions">
          {actions.map((action, index) => {
            const own = check.actions[index];
            const problems = unique([
              ...(own?.problems ?? []),
              ...(serverProblems.actions.get(action.key) ?? []),
            ]);
            const warnings = own?.warnings ?? [];
            const moment = momentOf.get(index);
            const number = index + 1;
            const kindId = control(action.key, "kind");
            const problemId = control(action.key, "problem");
            const unavailable = own?.call?.available === false ? own.call.reason : null;
            const choices = action.kind === "call" ? choicesOf(action) : [];
            const minutes = waitMinutes(action);
            const callOff = action.kind !== "call" && callUnavailable !== null;
            return (
              <li
                key={action.key}
                className={`flex min-w-0 flex-col gap-2 rounded-lg border px-3 py-2.5 ${
                  moment?.together === true ? "border-l-4 border-l-primary/50" : ""
                }`}
                data-testid="rule-action"
                data-kind={action.kind}
              >
                {moment !== undefined && (
                  <span
                    className="w-fit rounded-md bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary"
                    data-testid="rule-action-moment"
                  >
                    {moment.first
                      ? momentText(t, moment.minutes)
                      : t("notificationRules.words.sameTime")}
                  </span>
                )}
                <div className="flex min-w-0 flex-wrap items-end gap-2">
                  <Label htmlFor={kindId} className="sr-only">
                    {t("notificationRules.editor.actionLabel", { number })}
                  </Label>
                  <NativeSelect
                    id={kindId}
                    className="w-full max-w-full min-w-0"
                    value={action.kind}
                    disabled={disabled || action.original !== undefined}
                    aria-invalid={problems.length > 0 ? true : undefined}
                    aria-describedby={problems.length > 0 ? problemId : undefined}
                    onChange={(e) => {
                      const kind = ACTION_KINDS.find((k) => k === e.target.value) ?? "mention";
                      onChange(changeKind(actions, index, kind, callableIds[0]?.id ?? ""));
                    }}
                  >
                    {action.original !== undefined && (
                      <NativeSelectOption value={action.kind}>
                        {kindText(t, action.kind)}
                      </NativeSelectOption>
                    )}
                    <NativeSelectOption value="mention">
                      {kindText(t, "mention")}
                    </NativeSelectOption>
                    <NativeSelectOption value="call" disabled={callOff}>
                      {callOff && callUnavailable !== null
                        ? unavailableOption(kindText(t, "call"), callUnavailable)
                        : kindText(t, "call")}
                    </NativeSelectOption>
                    <NativeSelectOption value="wait">{kindText(t, "wait")}</NativeSelectOption>
                  </NativeSelect>
                  {choices.length > 1 && (
                    <div className="flex w-full min-w-0 flex-col gap-1">
                      <Label htmlFor={control(action.key, "gateway")}>
                        {t("notificationRules.gatewayChoice")}
                      </Label>
                      <NativeSelect
                        id={control(action.key, "gateway")}
                        className="w-full max-w-full min-w-0"
                        value={action.gatewayId}
                        disabled={disabled}
                        aria-label={t("notificationRules.editor.gatewayAt", { number })}
                        onChange={(e) =>
                          onChange(changeAction(actions, index, { gatewayId: e.target.value }))
                        }
                      >
                        {action.gatewayId === "" && <NativeSelectOption value="" disabled />}
                        {choices.map((c) => (
                          <NativeSelectOption key={c.id} value={c.id} disabled={c.off}>
                            {c.text}
                          </NativeSelectOption>
                        ))}
                      </NativeSelect>
                    </div>
                  )}
                  {action.kind === "wait" && (
                    <div className="flex items-center gap-2">
                      <Input
                        id={control(action.key, "minutes")}
                        type="number"
                        inputMode="numeric"
                        min={MIN_WAIT_MINUTES}
                        max={MAX_WAIT_MINUTES}
                        step={1}
                        className="w-20"
                        value={action.minutes}
                        disabled={disabled}
                        aria-label={t("notificationRules.editor.waitMinutes", { number })}
                        aria-invalid={problems.length > 0 ? true : undefined}
                        aria-describedby={problems.length > 0 ? problemId : undefined}
                        onChange={(e) =>
                          onChange(changeAction(actions, index, { minutes: e.target.value }))
                        }
                      />
                      <span className="text-sm" aria-hidden="true">
                        {t("notificationRules.editor.minutes", {
                          count: Number.isInteger(minutes) ? minutes : 0,
                        })}
                      </span>
                    </div>
                  )}
                </div>
                {/* One live region per action, present while empty, so that its problems are read once. */}
                <div aria-live="polite" className="empty:-mt-2">
                  {problems.length > 0 && (
                    <div
                      id={problemId}
                      className="flex flex-col gap-1"
                      data-testid="rule-action-problems"
                    >
                      {problems.map((p) => (
                        <p key={p} className="text-sm text-destructive wrap-anywhere">
                          {actionProblemText(t, p, noContact)}
                        </p>
                      ))}
                    </div>
                  )}
                </div>
                {unavailable !== null && (
                  <p
                    className="text-sm text-muted-foreground wrap-anywhere"
                    data-testid="rule-action-unavailable"
                  >
                    {unavailable === "gateway_deleted" ? deleted : noContact}
                  </p>
                )}
                {warnings.map((w) => (
                  <div
                    key={w}
                    className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm"
                    data-testid="rule-action-warning"
                  >
                    <span className="flex min-w-0 items-start gap-2">
                      <TriangleAlertIcon
                        aria-hidden="true"
                        className="mt-0.5 size-4 shrink-0 text-amber-700 dark:text-warning"
                      />
                      <span className="min-w-0 wrap-anywhere">
                        {w === "wait_at_end"
                          ? t("notificationRules.editor.warnings.waitAtEnd")
                          : t("notificationRules.editor.warnings.waitsInRow")}
                      </span>
                    </span>
                    {w === "waits_in_row" && own?.mergeable === true && (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={disabled}
                        onClick={() => {
                          focusNext.current = [control(actions[index - 1]?.key ?? "", "minutes")];
                          onChange(mergeWaits(actions, index));
                        }}
                      >
                        {t("notificationRules.editor.merge")}
                      </Button>
                    )}
                  </div>
                ))}
                <div className="flex flex-wrap gap-1">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    id={control(action.key, "up")}
                    disabled={disabled || index === 0}
                    aria-label={t("notificationRules.editor.moveUpAt", { number })}
                    onClick={() => {
                      focusNext.current = [control(action.key, "up"), control(action.key, "down")];
                      onChange(move(actions, index, -1));
                    }}
                  >
                    <ArrowUpIcon aria-hidden="true" />
                    {t("notificationRules.editor.moveUp")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    id={control(action.key, "down")}
                    disabled={disabled || index === actions.length - 1}
                    aria-label={t("notificationRules.editor.moveDownAt", { number })}
                    onClick={() => {
                      focusNext.current = [control(action.key, "down"), control(action.key, "up")];
                      onChange(move(actions, index, 1));
                    }}
                  >
                    <ArrowDownIcon aria-hidden="true" />
                    {t("notificationRules.editor.moveDown")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={disabled}
                    aria-label={t("notificationRules.editor.removeAt", { number })}
                    onClick={() => {
                      const next = actions[index + 1] ?? actions[index - 1];
                      focusNext.current =
                        next === undefined
                          ? [`${id}-add`]
                          : [control(next.key, "remove"), `${id}-add`];
                      onChange(removeAt(actions, index));
                    }}
                    id={control(action.key, "remove")}
                  >
                    <XIcon aria-hidden="true" />
                    {t("notificationRules.editor.remove")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={disabled || full}
                    aria-label={t("notificationRules.editor.addAfter", { number })}
                    onClick={() => add(index)}
                  >
                    <PlusIcon aria-hidden="true" />
                    {t("notificationRules.editor.add")}
                  </Button>
                </div>
              </li>
            );
          })}
        </ol>
      )}
      <div aria-live="polite" className="flex flex-col gap-1 empty:-mt-3">
        {ruleProblems.map((p) => (
          <p key={p} className="text-sm text-destructive" data-testid="rule-problem">
            {ruleProblemText(t, p)}
          </p>
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Button
          type="button"
          variant="outline"
          size="sm"
          id={`${id}-add`}
          disabled={disabled || full}
          aria-describedby={full ? `${id}-full` : undefined}
          onClick={() => add(actions.length - 1)}
        >
          <PlusIcon aria-hidden="true" />
          {t("notificationRules.editor.add")}
        </Button>
        {full && (
          <p id={`${id}-full`} className="text-sm text-muted-foreground" data-testid="rule-full">
            {t("notificationRules.editor.problems.tooMany")}
          </p>
        )}
      </div>
    </div>
  );
}
