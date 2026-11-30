// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences (C-41.FR-1 to FR-6, FR-8, FR-10): "Normal" and "Important" together,
// one under the other at phone width, each starting from the sequence in effect, its list of actions with the preview
// under it. The checks of notification_rule.limits keep "Save" unavailable while a problem remains; "Save" stores both
// rules as custom with If-Match, and a save that changes nothing sends nothing. Before the first save of a person who
// follows the Organization's rules the editor says that they will no longer follow them; while the edited rules equal
// the Organization's current ones it says so, with "Reset to the Organization's rules". A stale If-Match shows the
// rules as they are now beside the edits, which stay; a 422 shows its problems at the actions and rules its pointers
// name. "Cancel" leaves the rules as they were; leaving the page with unsaved edits asks first, through the router's
// blocker and the browser's beforeunload. The owner of the rules sets the text of a gateway without a confirmed contact
// and the operations that read and save them. A person's rules are never managed by the Terraform provider, so the
// editor shows no "Managed by" marker.

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getGetMyNotificationRulesQueryKey,
  getMyNotificationRules,
  resetMyNotificationRules,
  updateMyNotificationRules,
} from "../api/gen/endpoints/notification-rules/notification-rules";
import type {
  EntityRef,
  GatewayContact,
  NotificationRuleSet,
  NotificationRules,
  NotificationRulesUpdate,
} from "../api/gen/model";
import { isApiError, problemText } from "../lib/api";
import {
  type ActionDraft,
  type ActionProblem,
  type Draft,
  RULE_NAMES,
  type RuleName,
  type RuleProblem,
  checkDraft,
  draftOf,
  issuesOf,
  keptCalls,
  liveGateways,
  sameSet,
  setOf,
} from "../lib/notification-rule-editor";
import { ruleWords } from "../lib/notification-rules";
import { GatewayUnavailable } from "./gateway-unavailable";
import { NotificationRuleList } from "./notification-rule-list";
import { NotificationRulePreview } from "./notification-rule-preview";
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

/**
 * Whose rules the editor edits: the signed-in person's, in the profile. A User's on their page and the Organization's
 * default rules join this union with their pages.
 */
export type RulesOwner = { kind: "me" };

/** How the rules of an owner are read and saved, and the owner's text for a gateway without a confirmed contact. */
interface OwnerApi {
  queryKey: readonly unknown[];
  read: () => Promise<NotificationRules>;
  save: (update: NotificationRulesUpdate, etag: string) => Promise<NotificationRules>;
  reset: () => Promise<NotificationRules>;
  noContact: (t: TFunction) => string;
}

function ownerApi(owner: RulesOwner): OwnerApi {
  switch (owner.kind) {
    case "me":
      return {
        queryKey: getGetMyNotificationRulesQueryKey(),
        read: () => getMyNotificationRules(),
        save: (update, etag) =>
          updateMyNotificationRules(update, { headers: { "If-Match": etag } }),
        reset: () => resetMyNotificationRules(),
        noContact: (t) => t("notificationRules.noContact"),
      };
    default: {
      const unknown: never = owner.kind;
      return unknown;
    }
  }
}

/** A refusal of the server at a rule (key null) or at an action, by the action's key. */
type Issue =
  | { rule: RuleName; key: null; problem: RuleProblem }
  | { rule: RuleName; key: string; problem: ActionProblem };

/** The names of the gateways the rules name, deleted ones included, and those that exist. */
function gatewayNames(live: readonly EntityRef[], read: NotificationRuleSet): Map<string, string> {
  const out = new Map<string, string>();
  for (const action of [...read.normal, ...read.important]) {
    if (action.kind === "call" && action.gateway !== null && action.gateway !== undefined) {
      out.set(action.gateway.id, action.gateway.name);
    }
  }
  for (const g of live) {
    out.set(g.id, g.name);
  }
  return out;
}

/** Issues of a 422 at the actions of the draft that was sent. */
function issuesAt(sent: Draft, errors: readonly { pointer: string; code: string }[]) {
  const { issues, rest } = issuesOf(errors);
  const out: Issue[] = [];
  for (const issue of issues) {
    if (issue.index === null) {
      out.push({ rule: issue.rule, key: null, problem: issue.problem });
      continue;
    }
    const action: ActionDraft | undefined = sent[issue.rule][issue.index];
    if (action === undefined) {
      rest.push({ pointer: `/${issue.rule}`, code: issue.problem });
    } else {
      out.push({ rule: issue.rule, key: action.key, problem: issue.problem });
    }
  }
  return { issues: out, rest };
}

export interface NotificationRulesEditorProps {
  owner: RulesOwner;
  /** The rules in effect when the editor opened. */
  rules: NotificationRules;
  /** The owner's contacts at Notification gateways. */
  contacts: readonly GatewayContact[];
  /** The Notification gateways the viewer knows. */
  gateways: readonly EntityRef[];
  /** The Organization's current rules; undefined until they are read. */
  organization: NotificationRuleSet | undefined;
  onClose: () => void;
}

export function NotificationRulesEditor({
  owner,
  rules,
  contacts,
  gateways,
  organization,
  onClose,
}: NotificationRulesEditorProps) {
  const { t } = useTranslation();
  const id = useId();
  const queryClient = useQueryClient();
  const api = ownerApi(owner);
  // The rules the edits apply to: those read when the editor opened, or after a stale If-Match those read then.
  const [base, setBase] = useState(rules);
  const [draft, setDraft] = useState<Draft>(() => draftOf(rules));
  const [current, setCurrent] = useState<NotificationRules | null>(null);
  const [issues, setIssues] = useState<Issue[]>([]);
  const [failure, setFailure] = useState<unknown>(null);
  const done = (fresh: NotificationRules) => {
    queryClient.setQueryData(api.queryKey, fresh);
    onClose();
  };
  const save = useMutation({
    mutationFn: ({ update, etag }: { update: NotificationRulesUpdate; etag: string }) =>
      api.save(update, etag),
    onSuccess: done,
  });
  const reset = useMutation({ mutationFn: () => api.reset(), onSuccess: done });
  const pending = save.isPending || reset.isPending;

  const live = liveGateways(gateways, base);
  const names = gatewayNames(live, base);
  const confirmed = contacts.filter((c) => c.confirmed);
  const callable = new Set(
    live.filter((g) => confirmed.some((c) => c.connection.id === g.id)).map((g) => g.id),
  );
  const checks = checkDraft(draft, {
    gateways: live,
    callable,
    // Only the owner's stored calls are kept: those of the Organization's rules a person follows are not theirs.
    kept: keptCalls(base.state === "organization" ? null : base),
  });
  const sending = setOf(draft);
  const dirty = !sameSet(sending, base);
  const following = base.state === "organization";
  // "Call" and "Don't call" keep the Organization's rules as they were when chosen (C-31.FR-2), so they follow its
  // changes no more than custom rules do: the note is for custom rules, and for those of the other two once edited.
  const equal =
    !following &&
    (base.state === "custom" || dirty) &&
    organization !== undefined &&
    sameSet(sending, organization);
  const noContact = api.noContact(t);
  // A problem of the checks or of the server keeps "Save" unavailable; the line above it says why.
  const blocked = !checks.ok || issues.length > 0;

  const blocker = useBlocker({
    shouldBlockFn: () => dirty,
    enableBeforeUnload: false,
    withResolver: true,
  });
  useEffect(() => {
    if (!dirty) {
      return undefined;
    }
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      // Older browsers ask only when a value is set.
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const edit = (rule: RuleName, next: ActionDraft[]) => {
    setDraft((d) => ({ ...d, [rule]: next }));
    // The refusals of the other rule stay until it is edited too.
    setIssues((all) => all.filter((i) => i.rule !== rule));
    setFailure(null);
  };

  const reload = async () => {
    try {
      const fresh = await queryClient.fetchQuery({
        queryKey: api.queryKey,
        queryFn: api.read,
        staleTime: 0,
      });
      setBase(fresh);
      setCurrent(fresh);
    } catch (err) {
      setFailure(err);
    }
  };

  const onSave = () => {
    if (base.state === "custom" && !dirty) {
      onClose();
      return;
    }
    const sent = draft;
    setIssues([]);
    setFailure(null);
    setCurrent(null);
    save.mutate(
      { update: { state: "custom", ...setOf(sent) }, etag: base.etag },
      {
        onError: (err) => {
          if (isApiError(err) && err.status === 412) {
            void reload();
            return;
          }
          if (isApiError(err) && err.status === 422 && (err.errors?.length ?? 0) > 0) {
            const found = issuesAt(sent, err.errors ?? []);
            setIssues(found.issues);
            if (found.rest.length > 0) {
              setFailure(err);
            }
            return;
          }
          setFailure(err);
        },
      },
    );
  };

  const serverProblems = (rule: RuleName) => {
    const actions = new Map<string, ActionProblem[]>();
    const whole: RuleProblem[] = [];
    for (const issue of issues.filter((i) => i.rule === rule)) {
      if (issue.key === null) {
        whole.push(issue.problem);
      } else {
        actions.set(issue.key, [...(actions.get(issue.key) ?? []), issue.problem]);
      }
    }
    return { rule: whole, actions };
  };
  const title = (rule: RuleName) =>
    rule === "normal" ? t("notificationRules.normal") : t("notificationRules.important");

  return (
    <section
      aria-label={t("notificationRules.edit")}
      className="flex min-w-0 flex-col gap-4"
      data-testid="notification-rules-editor"
    >
      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        {RULE_NAMES.map((rule) => (
          <section
            key={rule}
            aria-labelledby={`${id}-${rule}`}
            className="flex min-w-0 flex-col gap-3 rounded-lg border p-3"
            data-testid={`editor-${rule}`}
          >
            <h3 id={`${id}-${rule}`} className="font-semibold">
              {title(rule)}
            </h3>
            <NotificationRuleList
              id={`${id}-${rule}-list`}
              actions={draft[rule]}
              check={checks[rule]}
              serverProblems={serverProblems(rule)}
              gateways={live}
              names={names}
              callable={callable}
              noContact={noContact}
              disabled={pending}
              onChange={(next) => edit(rule, next)}
            />
            <NotificationRulePreview
              rule={rule}
              actions={draft[rule]}
              check={checks[rule]}
              names={names}
              contacts={confirmed}
            />
          </section>
        ))}
      </div>
      {live.length === 0 && <GatewayUnavailable />}
      {current !== null && (
        <Alert data-testid="rules-stale">
          <AlertDescription className="flex flex-col gap-1 text-current">
            <span>{t("notificationRules.stale")}</span>
            <span className="font-medium">{t("notificationRules.editor.current")}</span>
            {RULE_NAMES.map((rule) => (
              <span key={rule} className="wrap-anywhere" data-testid={`rules-current-${rule}`}>
                {title(rule)}: {ruleWords(t, current[rule], confirmed)}.
              </span>
            ))}
          </AlertDescription>
        </Alert>
      )}
      {following && (
        <p className="text-sm text-muted-foreground" data-testid="rules-first-save">
          {t("notificationRules.editor.firstSave")}
        </p>
      )}
      {equal && (
        <p className="text-sm text-muted-foreground" data-testid="rules-equal">
          {t("notificationRules.editor.equalOrganization")}
        </p>
      )}
      {failure !== null && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">{problemText(t, failure)}</AlertDescription>
        </Alert>
      )}
      {blocked && (
        <p
          id={`${id}-blocked`}
          className="text-sm text-muted-foreground"
          data-testid="rules-blocked"
        >
          {t("notificationRules.editor.blocked")}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          disabled={pending || blocked}
          aria-describedby={blocked ? `${id}-blocked` : undefined}
          onClick={onSave}
        >
          {t("common.save")}
        </Button>
        {equal && (
          <Button
            type="button"
            variant="outline"
            disabled={pending}
            onClick={() => {
              setFailure(null);
              reset.mutate(undefined, { onError: (err) => setFailure(err) });
            }}
          >
            {t("notificationRules.reset")}
          </Button>
        )}
        <Button type="button" variant="outline" disabled={pending} onClick={onClose}>
          {t("common.cancel")}
        </Button>
      </div>
      <Dialog
        open={blocker.status === "blocked"}
        onOpenChange={(open) => {
          if (!open) {
            blocker.reset?.();
          }
        }}
      >
        <DialogContent closeLabel={t("common.close")}>
          <DialogHeader>
            <DialogTitle>{t("notificationRules.editor.leave.title")}</DialogTitle>
            <DialogDescription>{t("notificationRules.editor.leave.text")}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => blocker.reset?.()}>
              {t("notificationRules.editor.leave.stay")}
            </Button>
            <Button type="button" variant="destructive" onClick={() => blocker.proceed?.()}>
              {t("notificationRules.editor.leave.leave")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
