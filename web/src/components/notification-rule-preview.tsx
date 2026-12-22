// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// What happens when an Escalation step Pages the owner with one rule (C-41.FR-5), from the draft alone and without a
// request: the moments from the Page — "At once", "After N min" — each with what is made then: a Mention in the Thread,
// a direct message, a call to the masked contact through the named gateway, "a call that reaches nobody: {reason}" for a call that cannot
// run, or the same again; then the line on when it stops. It follows every change of the draft at once. Its title
// names whom it Pages: the viewer, a User, or anyone who follows the Organization's rules, whose calls name only their
// gateway.

import type { TFunction } from "i18next";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import type { GatewayContact } from "../api/gen/model";
import {
  type ActionCheck,
  type ActionDraft,
  type DirectOffers,
  directState,
  type Moment,
  type RuleCheck,
  type RuleName,
  type RulesOwner,
  maskContact,
  momentsOf,
  sameMoment,
} from "../lib/notification-rule-editor";
import { confirmedContact, directWords } from "../lib/notification-rules";
import { momentText } from "./notification-rule-list";

export interface RulePreviewProps {
  /** Whose rule it is, which the title names: the viewer by default. */
  owner?: RulesOwner;
  direct?: DirectOffers | null;
  rule: RuleName;
  actions: readonly ActionDraft[];
  check: RuleCheck;
  /** The names of the gateways the actions name. */
  names: ReadonlyMap<string, string>;
  /** The owner's contacts, whose masked text a call names; null for an owner without contacts, the Organization. */
  contacts: readonly GatewayContact[] | null;
}

function unreachable(t: TFunction, gatewayDeleted: boolean): string {
  return t("notificationRules.editor.preview.unreachable", {
    reason: gatewayDeleted
      ? t("notificationRules.editor.reasons.gatewayDeleted")
      : t("notificationRules.editor.reasons.noContact"),
  });
}

function callText(
  t: TFunction,
  action: ActionDraft,
  check: ActionCheck | undefined,
  names: ReadonlyMap<string, string>,
  contacts: readonly GatewayContact[] | null,
): string {
  const gateway = names.get(action.gatewayId) ?? "";
  if (check?.call?.available === false) {
    return unreachable(t, check.call.reason === "gateway_deleted");
  }
  if (check?.problems.includes("contact_required") === true) {
    return unreachable(t, false);
  }
  if (
    check?.problems.includes("gateway_deleted") === true ||
    check?.problems.includes("gateway_required") === true
  ) {
    return unreachable(t, true);
  }
  if (action.gatewayId === "") {
    return t("notificationRules.words.callThroughAny");
  }
  const contact = contacts === null ? undefined : confirmedContact(contacts, action.gatewayId);
  return contact === undefined
    ? t("notificationRules.words.callThrough", { gateway })
    : t("notificationRules.editor.callTo", { contact: maskContact(contact.contact), gateway });
}

/** What a moment makes, the actions of the same moment joined. */
function makes(
  t: TFunction,
  moment: Moment,
  check: RuleCheck,
  names: ReadonlyMap<string, string>,
  contacts: readonly GatewayContact[] | null,
): string {
  const parts: string[] = [];
  const mentions = moment.actions.filter((a) => a.kind === "mention").length;
  if (mentions > 0) {
    parts.push(t("notificationRules.words.mention", { count: mentions }));
  }
  moment.actions.forEach((action, j) => {
    if (action.kind === "call") {
      parts.push(callText(t, action, check.actions[moment.first + j], names, contacts));
    } else if (action.kind === "direct_message") {
      parts.push(directWords(t, action.link, action.unavailableReason));
    }
  });
  return parts.join(` ${t("notificationRules.words.and")} `);
}

/** The title of the preview: what happens when the owner, a User or anyone who follows the rules, is Paged. */
function titleText(t: TFunction, owner: RulesOwner, importance: string): string {
  switch (owner.kind) {
    case "user":
      return t("notificationRules.editor.preview.titleUser", { name: owner.name, importance });
    case "organization":
      return t("notificationRules.editor.preview.titleOrganization", { importance });
    default:
      return t("notificationRules.editor.preview.title", { importance });
  }
}

function againText(t: TFunction, moment: Moment): string {
  const [only] = moment.actions;
  if (moment.actions.length === 1 && only?.kind === "direct_message") {
    return t("notificationRules.editor.again.direct");
  }
  if (moment.actions.length === 1 && only?.kind === "call") {
    return t("notificationRules.editor.again.call");
  }
  if (moment.actions.length === 1 && only?.kind === "mention") {
    return t("notificationRules.editor.again.mention");
  }
  return t("notificationRules.editor.again.same");
}

export function NotificationRulePreview({
  owner = { kind: "me" },
  direct,
  rule,
  actions,
  check,
  names,
  contacts,
}: RulePreviewProps) {
  const { t } = useTranslation();
  const id = useId();
  const moments = momentsOf(
    actions.map((action) => {
      if (action.kind !== "direct_message" || !direct) return action;
      const { current, unavailableReason } = directState(action, direct);
      return { ...action, link: current, unavailableReason };
    }),
  );
  const texts = moments.map((m) => makes(t, m, check, names, contacts));
  const importance =
    rule === "normal"
      ? t("notificationRules.editor.preview.normally")
      : t("notificationRules.editor.preview.importantly");
  return (
    <section
      aria-labelledby={`${id}-title`}
      className="flex min-w-0 flex-col gap-2 rounded-lg border bg-muted/30 p-3"
      data-testid="rule-preview"
    >
      <h4 id={`${id}-title`} className="text-sm font-semibold">
        {titleText(t, owner, importance)}
      </h4>
      {moments.length > 0 && (
        <ol className="flex flex-col gap-1 text-sm">
          {moments.map((m, i) => {
            const before = moments[i - 1];
            const again =
              before !== undefined &&
              sameMoment(m, before) &&
              texts[i] === texts[i - 1] &&
              !m.actions.some((a) => a.kind === "direct_message" && a.unavailableReason);
            return (
              <li
                key={m.actions[0]?.key ?? i}
                className="wrap-anywhere"
                data-testid="preview-moment"
              >
                {t("notificationRules.editor.preview.moment", {
                  when: momentText(t, m.minutes),
                  what: again ? againText(t, m) : texts[i],
                })}
              </li>
            );
          })}
        </ol>
      )}
      <p className="text-sm text-muted-foreground" data-testid="preview-stops">
        {t("notificationRules.editor.preview.stops")}
      </p>
    </section>
  );
}
