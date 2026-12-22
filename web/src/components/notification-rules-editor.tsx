// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences (C-41.FR-1 to FR-11): "Learn more" about it, then "Normal" and
// "Important" together, one under the other at phone width, each starting from the sequence in effect, its list of
// actions with the preview under it.
// The checks of notification_rule.limits keep "Save" unavailable while a problem remains, and a save that changes
// nothing sends nothing. The owner of the rules sets the rest: the signed-in person's and a User's rules are stored as
// custom with If-Match, a call needs their confirmed contact, and before the first save of rules that follow the
// Organization's the editor says that they will no longer follow them, while rules edited to equal the Organization's
// current ones say so, with "Reset to the Organization's rules"; the Organization's default rules are stored as a change
// of its settings with the If-Match of all of them, a call needs only a Notification gateway, and the editor says that
// Users who follow them follow a change at once. A stale If-Match shows the rules as they are now beside the edits,
// which stay; a 422 shows its problems at the actions and rules its pointers name. "Cancel" leaves the rules as they
// were; leaving the page with unsaved edits asks first, through the router's blocker and the browser's beforeunload. A
// person's and a User's rules are never managed by the Terraform provider, so the editor shows no "Managed by" marker;
// the Organization's page shows its own warning above the editor.

import {
  type QueryClient,
  type QueryKey,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getListMyAccountLinksQueryKey,
  getListUserAccountLinksQueryKey,
} from "../api/gen/endpoints/account-links/account-links";
import {
  getGetMyNotificationRulesQueryKey,
  getGetUserNotificationRulesQueryKey,
  getMyNotificationRules,
  getUserNotificationRules,
  resetMyNotificationRules,
  updateMyNotificationRules,
  updateUserNotificationRules,
} from "../api/gen/endpoints/notification-rules/notification-rules";
import {
  getGetOrganizationQueryKey,
  getOrganization,
  updateOrganization,
} from "../api/gen/endpoints/organization/organization";
import type {
  EntityRef,
  GatewayContact,
  NotificationRuleAction,
  NotificationRuleSet,
  NotificationRules,
  NotificationRulesState,
  Organization,
} from "../api/gen/model";
import { isApiError, problemText } from "../lib/api";
import {
  type ActionDraft,
  type ActionProblem,
  type DirectOffers,
  type Draft,
  RULE_NAMES,
  type RuleName,
  type RuleProblem,
  type RulesOwner,
  checkDraft,
  draftOf,
  issuesOf,
  keptCalls,
  liveGateways,
  sameSet,
  setOf,
} from "../lib/notification-rule-editor";
import { ruleWords } from "../lib/notification-rules";
import { DocsLink } from "./docs-link";
import { GatewayUnavailable } from "./gateway-unavailable";
import { NotificationRuleList } from "./notification-rule-list";
import { NotificationRulePreview } from "./notification-rule-preview";
import { organizationInput } from "./organization-form";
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

export type { RulesOwner } from "../lib/notification-rule-editor";

/** The rules an editor edits as read: a person's with their state, or the Organization's, which have none. */
interface RulesRead {
  /** The state of a person's rules; null for the Organization's default rules. */
  state: NotificationRulesState | null;
  normal: NotificationRuleAction[];
  important: NotificationRuleAction[];
  etag: string;
  /** What the read answered, which the page's query keeps and the Organization's save sends back. */
  source:
    | { kind: "person"; rules: NotificationRules }
    | { kind: "organization"; organization: Organization };
}

function personRead(rules: NotificationRules): RulesRead {
  const { state, normal, important, etag } = rules;
  return { state, normal, important, etag, source: { kind: "person", rules } };
}

function organizationRead(organization: Organization): RulesRead {
  const { normal, important } = organization.notification_rules;
  return {
    state: null,
    normal,
    important,
    etag: organization.etag,
    source: { kind: "organization", organization },
  };
}

function raw(read: RulesRead): NotificationRules | Organization {
  return read.source.kind === "person" ? read.source.rules : read.source.organization;
}

/** How the rules of an owner are read and saved, and the owner's texts. */
interface OwnerApi {
  queryKey: readonly unknown[];
  read: () => Promise<RulesRead>;
  /** Stores both rules: a person's as custom, the Organization's as a change of its settings. */
  save: (set: NotificationRuleSet, base: RulesRead) => Promise<RulesRead>;
  /** "Reset to the Organization's rules"; none for the Organization's own rules. */
  reset: ((base: RulesRead) => Promise<RulesRead>) | null;
  /** Whether a call needs the owner's confirmed contact; the Organization has none. */
  contacts: boolean;
  /** Where the field errors of a refusal point: the Organization's rules are a field of its settings. */
  pointer: string;
  noContact: (t: TFunction) => string;
  /** The note under the rules: before the first save of rules that follow the Organization's, or always for its own. */
  note: (t: TFunction, base: RulesRead) => string | null;
}

const ifMatch = (etag: string) => ({ headers: { "If-Match": etag } });

function ownerApi(owner: RulesOwner): OwnerApi {
  switch (owner.kind) {
    case "me":
      return {
        queryKey: getGetMyNotificationRulesQueryKey(),
        read: () => getMyNotificationRules().then(personRead),
        save: (set, base) =>
          updateMyNotificationRules({ state: "custom", ...set }, ifMatch(base.etag)).then(
            personRead,
          ),
        reset: () => resetMyNotificationRules().then(personRead),
        contacts: true,
        pointer: "",
        noContact: (t) => t("notificationRules.noContact"),
        note: (t, base) =>
          base.state === "organization" ? t("notificationRules.editor.firstSave") : null,
      };
    case "user":
      return {
        queryKey: getGetUserNotificationRulesQueryKey(owner.id),
        read: () => getUserNotificationRules(owner.id).then(personRead),
        save: (set, base) =>
          updateUserNotificationRules(
            owner.id,
            { state: "custom", ...set },
            ifMatch(base.etag),
          ).then(personRead),
        reset: (base) =>
          updateUserNotificationRules(owner.id, { state: "organization" }, ifMatch(base.etag)).then(
            personRead,
          ),
        contacts: true,
        pointer: "",
        noContact: (t) => t("notificationRules.noContactUser", { name: owner.name }),
        note: (t, base) =>
          base.state === "organization"
            ? t("notificationRules.editor.firstSaveUser", { name: owner.name })
            : null,
      };
    case "organization":
      return {
        queryKey: getGetOrganizationQueryKey(),
        read: () => getOrganization().then(organizationRead),
        save: (set, base) => {
          if (base.source.kind !== "organization") {
            return Promise.reject(new Error("the Organization's rules were not read"));
          }
          // Every other setting goes back as read, without the mark, which keeps it (C-33.FR-11).
          const update = organizationInput(base.source.organization, { notification_rules: set });
          return updateOrganization(update, ifMatch(base.etag)).then(organizationRead);
        },
        reset: null,
        contacts: false,
        pointer: "/notification_rules",
        noContact: () => "",
        note: (t) => t("notificationRules.editor.organizationFollow"),
      };
    default: {
      const unknown: never = owner;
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
function issuesAt(
  sent: Draft,
  errors: readonly { pointer: string; code: string }[],
  prefix: string,
) {
  const { issues, rest } = issuesOf(errors, prefix);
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

/** A read started by a live hint or refusal may still hold the version this save replaced. */
export async function cacheSavedRules(
  client: QueryClient,
  queryKey: QueryKey,
  saved: NotificationRules | Organization,
) {
  await client.cancelQueries({ queryKey, exact: true });
  client.setQueryData(queryKey, saved);
}

export interface NotificationRulesEditorProps {
  owner: RulesOwner;
  /** Only personal rules can name an Account link. */
  direct: DirectOffers | null;
  linkError?: unknown;
  /** The rules in effect when the editor opened: a person's, or the Organization as read for its own. */
  rules: NotificationRules | Organization;
  /** The owner's contacts at Notification gateways; none for the Organization. */
  contacts: readonly GatewayContact[];
  /** The Notification gateways the viewer knows. */
  gateways: readonly EntityRef[];
  /** The Organization's current rules, which a person's are compared with; undefined until read, or for its own. */
  organization: NotificationRuleSet | undefined;
  onClose: () => void;
  /** Called with what a save or a reset stored, before the editor closes: the Organization for its own rules. */
  onSaved?: (saved: NotificationRules | Organization) => void;
}

export function NotificationRulesEditor({
  owner,
  direct,
  linkError,
  rules,
  contacts,
  gateways,
  organization,
  onClose,
  onSaved,
}: NotificationRulesEditorProps) {
  const { t } = useTranslation();
  const id = useId();
  const queryClient = useQueryClient();
  const api = ownerApi(owner);
  // The rules the edits apply to: those read when the editor opened, or after a stale If-Match those read then.
  const [base, setBase] = useState<RulesRead>(() =>
    "notification_rules" in rules ? organizationRead(rules) : personRead(rules),
  );
  const [draft, setDraft] = useState<Draft>(() => draftOf(base));
  const [current, setCurrent] = useState<RulesRead | null>(null);
  const [issues, setIssues] = useState<Issue[]>([]);
  const [failure, setFailure] = useState<unknown>(null);
  // A 412 reads directly, outside the query cache. Only the latest read in this open editor may apply.
  const recovery = useRef<Promise<RulesRead> | null>(null);
  useEffect(
    () => () => {
      recovery.current = null;
    },
    [],
  );
  const done = async (fresh: RulesRead) => {
    recovery.current = null;
    // The page hears of the save before its query does, so that nothing on it takes the save for someone else's.
    onSaved?.(raw(fresh));
    await cacheSavedRules(queryClient, api.queryKey, raw(fresh));
    onClose();
  };
  const save = useMutation({
    mutationFn: ({ set, from }: { set: NotificationRuleSet; from: RulesRead }) =>
      api.save(set, from),
    onSuccess: done,
  });
  const reset = useMutation({
    mutationFn: (from: RulesRead) => (api.reset === null ? Promise.resolve(from) : api.reset(from)),
    onSuccess: done,
  });
  const pending = save.isPending || reset.isPending;

  const live = liveGateways(gateways, base);
  const names = gatewayNames(live, base);
  // The Organization has no contacts: a call is offered through every Notification gateway.
  const confirmed = api.contacts ? contacts.filter((c) => c.confirmed) : null;
  const callable =
    confirmed === null
      ? null
      : new Set(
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
  const note = api.note(t, base);
  // "Call" and "Don't call" keep the Organization's rules as they were when chosen (C-31.FR-2), so they follow its
  // changes no more than custom rules do: the note is for custom rules, and for those of the other two once edited.
  const equal =
    api.reset !== null &&
    base.state !== "organization" &&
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

  const linksKey =
    owner.kind === "organization"
      ? null
      : owner.kind === "me"
        ? getListMyAccountLinksQueryKey()
        : getListUserAccountLinksQueryKey(owner.id);
  // Re-enabling allows retrying the same draft after the server refused direct messages.
  const [previousEnabled, setPreviousEnabled] = useState(direct?.enabled);
  if (direct?.enabled !== previousEnabled) {
    setPreviousEnabled(direct?.enabled);
    if (direct?.enabled)
      setIssues((all) => all.filter((i) => i.problem !== "direct_messages_disabled"));
  }

  // Another tab can link an account after the automatic choice was made. Refresh the choices so
  // the person can fix a refusal in place, keeping the link they chose across a stale If-Match.
  const refreshLinks = () => {
    if (!linksKey) return;
    void queryClient.invalidateQueries({ queryKey: linksKey, exact: true });
    void queryClient.invalidateQueries({ queryKey: getGetOrganizationQueryKey() });
  };

  const reload = async () => {
    refreshLinks();
    const request = api.read();
    recovery.current = request;
    try {
      const fresh = await request;
      if (recovery.current !== request) return;
      queryClient.setQueryData(api.queryKey, raw(fresh));
      setBase(fresh);
      setCurrent(fresh);
    } catch (err) {
      if (recovery.current === request) setFailure(err);
    }
  };

  const onSave = () => {
    recovery.current = null;
    // Custom rules, or the Organization's, saved unchanged change nothing; the other states become custom.
    if ((base.state === "custom" || base.state === null) && !dirty) {
      onClose();
      return;
    }
    const sent = draft;
    setIssues([]);
    setFailure(null);
    setCurrent(null);
    save.mutate(
      { set: setOf(sent, direct?.soleId), from: base },
      {
        onError: (err) => {
          if (isApiError(err) && err.status === 412) {
            void reload();
            return;
          }
          if (isApiError(err) && err.status === 422 && (err.errors?.length ?? 0) > 0) {
            const found = issuesAt(sent, err.errors ?? [], api.pointer);
            setIssues(found.issues);
            if (
              found.issues.some(
                (i) =>
                  i.problem === "account_link_choice" ||
                  i.problem === "account_link_required" ||
                  i.problem === "direct_messages_disabled",
              )
            ) {
              refreshLinks();
              // Cancel may close the editor before the settings read returns.
              void queryClient.invalidateQueries({ queryKey: api.queryKey, exact: true });
            }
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
      <DocsLink
        to="field.notification_rules_editor"
        kind="learn_more"
        about={t("notificationRules.edit")}
      />
      {/* Side by side only where the editor itself is wide: the profile and a User's page, not Alert handling. */}
      <div className="@container min-w-0">
        <div className="grid min-w-0 gap-4 @3xl:grid-cols-2">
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
                direct={direct}
                noContact={noContact}
                disabled={pending}
                onChange={(next) => edit(rule, next)}
              />
              <NotificationRulePreview
                owner={owner}
                direct={direct}
                rule={rule}
                actions={draft[rule]}
                check={checks[rule]}
                names={names}
                contacts={confirmed}
              />
            </section>
          ))}
        </div>
      </div>
      {direct && !direct.linksKnown && linkError == null && (
        <p className="text-sm text-muted-foreground" role="status" data-testid="rule-links-loading">
          {t("common.loading")}
        </p>
      )}
      {linkError != null && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">{problemText(t, linkError)}</AlertDescription>
        </Alert>
      )}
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
      {note !== null && (
        <p
          className="text-sm text-muted-foreground"
          data-testid={owner.kind === "organization" ? "rules-follow" : "rules-first-save"}
        >
          {note}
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
              reset.mutate(base, { onError: (err) => setFailure(err) });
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
