// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The before/after diff of an Audit log entry (C-03.FR-14, C-03.FR-15). A Secret shows only that it changed
// (C-03.FR-21); a value that deleting a user erased arrives as "[erased]" and is shown as such, translated (C-03.FR-13).
// The start, the end and the early close of a Maintenance window show in the time zone of the profile (C-34.FR-4).

import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import type { AuditDiffEntry } from "../api/gen/model";
import { objectTypeText } from "../lib/maintenance";
import { useTimeFormat } from "../lib/time";

/** The marker the API puts in place of a value that deleting a user erased. */
export const ERASED = "[erased]";

/** The names of the changed fields of a user. */
function userField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("audit.fields.name");
    case "/login":
      return t("audit.fields.login");
    case "/email":
      return t("audit.fields.email");
    case "/role":
      return t("audit.fields.role");
    case "/status":
      return t("audit.fields.status");
    case "/password":
      return t("audit.fields.password");
    case "/sign_in_method":
      return t("audit.fields.signInMethod");
    case "/time_zone":
      return t("profile.preferences.timeZone");
    case "/language":
      return t("profile.preferences.language");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Service account. */
function serviceAccountField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("serviceAccounts.fields.name");
    case "/role":
      return t("serviceAccounts.fields.role");
    case "/status":
      return t("audit.fields.status");
    default:
      return undefined;
  }
}

/** The names of the changed fields of an Integration. */
function integrationField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("integrations.fields.name");
    case "/description":
      return t("integrations.fields.description");
    case "/connection_mode":
      return t("integrations.fields.connectionMode");
    case "/static_labels":
      return t("integrations.fields.staticLabels");
    case "/duplicate_window_seconds":
      return t("audit.fields.duplicateWindowSeconds");
    case "/heartbeat/enabled":
      return t("audit.fields.heartbeatEnabled");
    case "/heartbeat/timeout_seconds":
      return t("audit.fields.heartbeatTimeoutSeconds");
    case "/deleted_at":
      return t("audit.fields.deletedAt");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Route, its policy fields included, and of the order of the Routes. */
function routeField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("routes.fields.name");
    case "/description":
      return t("routes.fields.description");
    case "/matchers":
      return t("routes.fields.matchers");
    case "/minimum_severity":
      return t("routes.fields.minimumSeverity");
    case "/owning_team_id":
      return t("teams.owner.label");
    case "/urgent":
      return t("routes.fields.urgent");
    case "/group_key":
      return t("routes.fields.groupKey");
    case "/destination_ids":
    case "/destination_entries":
      return t("audit.fields.destinations");
    case "/chain_entries":
      return t("audit.fields.chainEntries");
    case "/deliver_to_teams":
      return t("audit.fields.deliverToTeams");
    case "/run_team_chains":
      return t("audit.fields.runTeamChains");
    case "/message_labels":
      return t("audit.fields.messageLabels");
    case "/own_message_labels":
      return t("audit.fields.ownMessageLabels");
    case "/message_layout":
      return t("audit.fields.messageLayout");
    case "/own_message_layout":
      return t("audit.fields.ownMessageLayout");
    case "/policy/reopen_window_seconds":
      return t("audit.fields.reopenWindowSeconds");
    case "/policy/grace_period_seconds":
      return t("audit.fields.gracePeriodSeconds");
    case "/policy/urgent_rise_removes_ack":
      return t("audit.fields.urgentRiseRemovesAck");
    case "/policy/snooze_durations_seconds":
      return t("audit.fields.snoozeDurationsSeconds");
    case "/policy/thread_batching_window_seconds":
      return t("audit.fields.threadBatchingWindowSeconds");
    case "/policy/storm_threshold":
      return t("audit.fields.stormThreshold");
    case "/policy/language":
      return t("audit.fields.messageLanguage");
    case "/policy/templates/root_message":
      return t("audit.fields.rootMessageTemplate");
    case "/policy/templates/line":
      return t("audit.fields.lineTemplate");
    case "/policy/templates/ack_timeout_notice":
      return t("audit.fields.ackTimeoutNoticeTemplate");
    case "/policy/ack_timeout/enabled":
      return t("audit.fields.ackTimeoutEnabled");
    case "/policy/ack_timeout/first_interval_seconds":
      return t("audit.fields.ackTimeoutFirstIntervalSeconds");
    case "/policy/reminders/enabled":
      return t("audit.fields.remindersEnabled");
    case "/policy/reminders/first_interval_seconds":
      return t("audit.fields.remindersFirstIntervalSeconds");
    case "/policy/reminders/cap_seconds":
      return t("audit.fields.remindersCapSeconds");
    case "/policy/auto_unacknowledge":
      return t("audit.fields.autoUnacknowledge");
    case "/policy/loud_events":
      return t("audit.fields.loudEvents");
    case "/policy/new_alerts_remove_ack":
      return t("audit.fields.newAlertsRemoveAck");
    case "/deleted_at":
      return t("audit.fields.deletedAt");
    case "/route_ids":
      return t("audit.fields.routeOrder");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Lookup table. */
function lookupTableField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("lookupTables.fields.name");
    case "/description":
      return t("lookupTables.fields.description");
    case "/columns":
      return t("lookupTables.fields.columns");
    case "/entries":
      return t("lookupTables.fields.rows");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Link rule. */
function linkRuleField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("linkRules.fields.name");
    case "/matchers":
      return t("linkRules.fields.matchers");
    case "/scope/type":
      return t("linkRules.fields.scope");
    case "/scope/label":
      return t("linkRules.fields.scopeLabel");
    case "/url_template":
      return t("linkRules.fields.urlTemplate");
    default:
      return undefined;
  }
}

/**
 * The names of the changed fields of a Connection of any type, as its form names them; the token, the push secret, the
 * Slack app-level token and signing secret and the proxy password are Secrets. The diff does not say the Connection's
 * type, so the token is named for all of them.
 */
function connectionField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("connections.fields.name");
    case "/server_url":
      return t("connections.fields.serverUrl");
    case "/bot_api_base_url":
      return t("connections.fields.botApiBaseUrl");
    case "/update_mode":
      return t("connections.fields.updateMode");
    case "/base_url":
      return t("connections.bridge.baseUrl");
    case "/event_delivery":
      return t("connections.bridge.eventDelivery");
    case "/push_secret":
      return t("connections.bridge.pushSecret");
    case "/event_mode":
      return t("connections.slack.eventMode");
    case "/app_token":
      return t("connections.slack.appToken");
    case "/slack_signing_secret":
      return t("connections.slack.signingSecret");
    case "/bot_token":
      return t("audit.fields.token");
    case "/limiter/limit":
      return t("audit.fields.limiterLimit");
    case "/limiter/per_seconds":
      return t("audit.fields.limiterPerSeconds");
    case "/proxy/enabled":
      return t("audit.fields.proxyEnabled");
    case "/proxy/type":
      return t("audit.fields.proxyType");
    case "/proxy/address":
      return t("audit.fields.proxyAddress");
    case "/proxy/username":
      return t("audit.fields.proxyUsername");
    case "/proxy/password":
      return t("audit.fields.proxyPassword");
    case "/deleted_at":
      return t("audit.fields.deletedAt");
    default:
      return undefined;
  }
}

/** The names of the changed fields of the Organization; the button set is one field. */
function organizationField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/default_message_profile_id":
      return t("audit.fields.defaultMessageProfile");
    case "/message_label_exclusions":
      return t("audit.fields.messageLabelExclusions");
    case "/managed_by":
      return t("audit.fields.managedBy");
    case "/message_status_styles/firing/emoji":
      return t("audit.fields.statusFiringEmoji");
    case "/message_status_styles/firing/color":
      return t("audit.fields.statusFiringColor");
    case "/message_status_styles/acknowledged/emoji":
      return t("audit.fields.statusAcknowledgedEmoji");
    case "/message_status_styles/acknowledged/color":
      return t("audit.fields.statusAcknowledgedColor");
    case "/message_status_styles/snoozed/emoji":
      return t("audit.fields.statusSnoozedEmoji");
    case "/message_status_styles/snoozed/color":
      return t("audit.fields.statusSnoozedColor");
    case "/message_status_styles/resolved/emoji":
      return t("audit.fields.statusResolvedEmoji");
    case "/message_status_styles/resolved/color":
      return t("audit.fields.statusResolvedColor");
    case "/message_status_styles/storm/emoji":
      return t("audit.fields.statusStormEmoji");
    case "/message_status_styles/storm/color":
      return t("audit.fields.statusStormColor");
    case "/totp_required":
      return t("audit.fields.totpRequired");
    case "/buttons":
      return t("audit.fields.buttons");
    case "/direct_messages":
      return t("organization.alertHandling.direct");
    case "/team_label":
      return t("organization.general.teamLabel");
    case "/notification_rules/normal":
      return t("audit.fields.defaultRuleNormal");
    case "/notification_rules/important":
      return t("audit.fields.defaultRuleImportant");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Destination; the Mentions and the button set are one field each. */
function destinationField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("destinations.fields.name");
    case "/owning_team_id":
      return t("teams.owner.label");
    case "/connection_id":
      return t("destinations.mattermost.connection");
    case "/team_id":
      return t("destinations.mattermost.team");
    case "/channel_id":
      return t("destinations.mattermost.channel");
    case "/mentions":
    case "/mention_entries":
      return t("mentions.title");
    case "/buttons":
      return t("audit.fields.buttons");
    case "/limiter/limit":
      return t("audit.fields.limiterLimit");
    case "/limiter/per_seconds":
      return t("audit.fields.limiterPerSeconds");
    case "/deleted_at":
      return t("audit.fields.deletedAt");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Team. */
function teamField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("teams.fields.name");
    case "/slug":
      return t("teams.fields.slug");
    case "/description":
      return t("teams.form.description");
    case "/idp_entries":
      return t("teams.idp.title");
    case "/working_hours":
      return t("teams.hours.title");
    case "/matchers":
      return t("teams.rules.matchersField");
    case "/destination_entries":
      return t("teams.destinations.title");
    case "/chain_entries":
      return t("audit.fields.chainEntries");
    case "/team_mentions":
      return t("teams.mentions.title");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Schedule. */
function scheduleField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/name":
      return t("schedule.fields.name");
    case "/rotation_layers":
      return t("schedule.layers.title");
    case "/main":
      return t("audit.fields.scheduleMain");
    case "/gap_alert":
      return t("audit.fields.scheduleGapAlert");
    case "/time_zone":
      return t("schedule.fields.timeZone");
    default:
      return undefined;
  }
}

/** The names of the changed fields of an Escalation chain (escalation_chain.*); a step is a line of /steps. */
function escalationChainField(t: TFunction, pointer: string): string | undefined {
  if (pointer === "/steps" || pointer.startsWith("/steps/")) {
    return t("escalation.steps.title");
  }
  switch (pointer) {
    case "/name":
      return t("escalation.form.name");
    case "/description":
      return t("escalation.form.description");
    case "/owning_team_id":
      return t("escalation.form.owner");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a contact at a Notification gateway (gateway_contact.*). */
function gatewayContactField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/connection":
      return t("audit.fields.gateway");
    case "/contact":
      return t("audit.fields.contact");
    case "/confirmed":
      return t("audit.fields.contactConfirmed");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a User's Notification rules (notification_rules.updated). */
function notificationRulesField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/state":
      return t("audit.fields.rulesState");
    case "/gateway_id":
      return t("audit.fields.rulesGateway");
    case "/normal":
      return t("notificationRules.normal");
    case "/important":
      return t("notificationRules.important");
    default:
      return undefined;
  }
}

/** The names of the changed fields of a Maintenance window (maintenance_window.*). */
function maintenanceWindowField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/object/type":
      return t("maintenance.audit.objectType");
    case "/object/id":
      return t("maintenance.audit.object");
    case "/start":
      return t("maintenance.form.start");
    case "/end":
      return t("maintenance.form.end");
    case "/reason":
      return t("maintenance.reason");
    case "/urgent_passes":
      return t("maintenance.urgentPasses");
    case "/closed_at":
      return t("maintenance.audit.closedAt");
    default:
      return undefined;
  }
}

/** The names of the changed fields of the OIDC settings. */
function oidcField(t: TFunction, pointer: string): string | undefined {
  switch (pointer) {
    case "/enabled":
      return t("audit.fields.oidcEnabled");
    case "/display_name":
      return t("oidc.fields.displayName");
    case "/issuer_url":
      return t("oidc.fields.issuerUrl");
    case "/client_id":
      return t("oidc.fields.clientId");
    case "/client_secret":
      return t("oidc.fields.clientSecret");
    case "/client_secret_expires_on":
      return t("oidc.fields.secretExpiresOn");
    case "/scopes":
      return t("oidc.fields.scopes");
    case "/groups_claim":
      return t("oidc.fields.groupsClaim");
    case "/group_mappings":
      return t("oidc.mapping.title");
    case "/unmatched_role":
      return t("oidc.fields.unmatchedRole");
    case "/sync_role":
      return t("oidc.fields.syncRole");
    case "/skip_totp_with_idp_mfa":
      return t("oidc.fields.skipTotp");
    case "/proxy/enabled":
      return t("audit.fields.proxyEnabled");
    case "/proxy/type":
      return t("audit.fields.proxyType");
    case "/proxy/address":
      return t("audit.fields.proxyAddress");
    case "/proxy/username":
      return t("audit.fields.proxyUsername");
    case "/proxy/password":
      return t("audit.fields.proxyPassword");
    default:
      return undefined;
  }
}

/**
 * The name of a changed field of a resource type; a field without a name of its own shows its JSON pointer. Each
 * resource type whose changes the Audit log records names its fields here.
 */
export function fieldLabel(
  t: TFunction,
  resourceType: string | null | undefined,
  pointer: string,
): string {
  let label: string | undefined;
  switch (resourceType) {
    case "user":
      label = userField(t, pointer);
      break;
    case "service_account":
      label = serviceAccountField(t, pointer);
      break;
    case "integration":
      label = integrationField(t, pointer);
      break;
    case "oidc_settings":
      label = oidcField(t, pointer);
      break;
    case "route":
      label = routeField(t, pointer);
      break;
    case "message_profile":
      switch (pointer) {
        case "/name":
          return t("audit.fields.name");
        case "/owning_team_id":
          return t("teams.owner.label");
        case "/managed_by":
          return t("audit.fields.managedBy");
        case "/document":
          return t("audit.fields.messageProfileDocument");
      }
      break;
    case "organization":
      label = organizationField(t, pointer);
      break;
    case "lookup_table":
      label = lookupTableField(t, pointer);
      break;
    case "link_rule":
      label = linkRuleField(t, pointer);
      break;
    case "connection":
      label = connectionField(t, pointer);
      break;
    case "destination":
      label = destinationField(t, pointer);
      break;
    case "team":
      label = teamField(t, pointer);
      break;
    case "schedule":
      label = scheduleField(t, pointer);
      break;
    case "escalation_chain":
      label = escalationChainField(t, pointer);
      break;
    case "gateway_contact":
      label = gatewayContactField(t, pointer);
      break;
    case "notification_rules":
      label = notificationRulesField(t, pointer);
      break;
    case "maintenance_window":
      label = maintenanceWindowField(t, pointer);
      break;
    default:
      break;
  }
  return label ?? pointer;
}

/** A value of a diff in one line: text as it is, other JSON compact. */
function valueText(t: TFunction, value: unknown): string {
  if (value === undefined || value === null) {
    return "—";
  }
  if (value === "") {
    return t("audit.emptyValue");
  }
  if (typeof value === "string") {
    return value;
  }
  if (typeof value === "boolean") {
    return value ? t("audit.yes") : t("audit.no");
  }
  return JSON.stringify(value);
}

/** The fields whose values are instants, by resource type: they show in the time zone of the profile. */
const INSTANTS: Readonly<Record<string, readonly string[]>> = {
  maintenance_window: ["/start", "/end", "/closed_at"],
};

/** An instant of a diff in the time zone of the profile, with the value as recorded on hover. */
function InstantValue({ value }: { value: string }) {
  const { dateTime } = useTimeFormat();
  return (
    <time dateTime={value} title={value} className="font-mono text-xs">
      {dateTime(value)}
    </time>
  );
}

/** A value of a field as its resource type shows it: an instant in the time zone of the profile, the kind of the object of a Maintenance window in words, anything else as recorded. */
function FieldValue({
  value,
  resourceType,
  pointer,
}: {
  value: unknown;
  resourceType: string | null | undefined;
  pointer: string;
}) {
  const { t } = useTranslation();
  const type = resourceType ?? "";
  if (
    typeof value === "string" &&
    !Number.isNaN(Date.parse(value)) &&
    INSTANTS[type]?.includes(pointer)
  ) {
    return <InstantValue value={value} />;
  }
  if (
    type === "maintenance_window" &&
    pointer === "/object/type" &&
    (value === "integration" || value === "route" || value === "team")
  ) {
    return <span className="font-mono text-xs">{objectTypeText(t, value)}</span>;
  }
  return <Value value={value} />;
}

function Value({ value }: { value: unknown }) {
  const { t } = useTranslation();
  if (value === ERASED) {
    return (
      <span className="text-muted-foreground italic" data-erased="true">
        {t("audit.erased")}
      </span>
    );
  }
  const empty = value === undefined || value === null || value === "";
  return (
    <span className={empty ? "text-muted-foreground" : "font-mono text-xs break-all"}>
      {valueText(t, value)}
    </span>
  );
}

export function AuditDiff({
  diff,
  resourceType,
}: {
  diff: readonly AuditDiffEntry[] | undefined;
  resourceType: string | null | undefined;
}) {
  const { t } = useTranslation();
  if (diff === undefined || diff.length === 0) {
    return <span className="text-muted-foreground">—</span>;
  }
  return (
    <dl className="flex flex-col gap-1" data-testid="audit-diff">
      {diff.map((entry) => (
        <div key={entry.pointer} className="flex flex-wrap items-baseline gap-x-1.5">
          <dt className="font-medium">{fieldLabel(t, resourceType, entry.pointer)}:</dt>
          <dd className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
            {entry.secret_changed === true ? (
              <span>{t("audit.secretChanged")}</span>
            ) : (
              <>
                <FieldValue
                  value={entry.before}
                  resourceType={resourceType}
                  pointer={entry.pointer}
                />
                <span aria-hidden="true">→</span>
                <span className="sr-only">{t("audit.to")}</span>
                <FieldValue
                  value={entry.after}
                  resourceType={resourceType}
                  pointer={entry.pointer}
                />
              </>
            )}
          </dd>
        </div>
      ))}
    </dl>
  );
}
