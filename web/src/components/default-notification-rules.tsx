// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Organization's default Notification rules on Organization → Alert handling (C-20.FR-1, C-31.FR-2, C-41.FR-9): the
// normal and the important rule in words, the note that they change here or through the API (`updateOrganization`) with
// the same checks, and the link to the documentation. For organization:write, "Edit sequences" opens the editor of
// whole sequences, which saves them as a change of the Organization's settings and hands the page the version saved;
// a refused list of the gateways shows its refusal instead; everyone else keeps the words. A User who follows the
// Organization's rules gets a change at once. The page's own warning of a "Managed by" mark stands for the editor's.

import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import type { Organization } from "../api/gen/model";
import { problemText } from "../lib/api";
import { ruleWords } from "../lib/notification-rules";
import { useCan } from "./app-shell";
import { DocsLink } from "./docs-link";
import { NotificationRulesEditor } from "./notification-rules-editor";
import { useKnownGateways } from "./notification-rules-section";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";

function RuleLine({ label, text, testId }: { label: string; text: string; testId: string }) {
  return (
    <div className="rounded-lg border bg-muted/30 p-3.5">
      <p data-testid={testId} className="text-sm wrap-anywhere">
        <span className="font-semibold">{label}:</span> {text}.
      </p>
    </div>
  );
}

export function DefaultNotificationRules({
  organization,
  onSaved,
}: {
  organization: Organization;
  /** Called with the Organization the editor saved, which is the page's newest version of its settings. */
  onSaved?: (saved: Organization) => void;
}) {
  const { t } = useTranslation();
  const canWrite = useCan("organization:write");
  const [editing, setEditing] = useState(false);
  const known = useKnownGateways([]);
  // The gateways are needed to edit: a refused list shows its refusal instead of an editor without them.
  const failed = editing && known.failed !== null && known.failed !== undefined;
  // The focus goes back to "Edit sequences" when the editor closes.
  const editButton = useRef<HTMLButtonElement>(null);
  const refocus = useRef(false);
  useEffect(() => {
    if (refocus.current && !editing) {
      refocus.current = false;
      editButton.current?.focus();
    }
  });
  const rules = organization.notification_rules;
  return (
    <Card data-testid="default-notification-rules">
      <CardHeader>
        <CardTitle>
          <h2>{t("organization.defaultRules.title")}</h2>
        </CardTitle>
        <CardDescription>{t("organization.defaultRules.hint")}</CardDescription>
        <DocsLink
          to="field.notification_rules"
          kind="learn_more"
          about={t("docs.fields.notificationRules")}
        />
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {failed && (
          <p className="text-sm text-destructive" role="alert" data-testid="default-rules-failed">
            {problemText(t, known.failed)}
          </p>
        )}
        {editing && known.settled && !failed ? (
          <NotificationRulesEditor
            owner={{ kind: "organization" }}
            rules={organization}
            contacts={[]}
            gateways={known.gateways}
            organization={undefined}
            direct={null}
            onClose={() => {
              refocus.current = true;
              setEditing(false);
            }}
            onSaved={(saved) => {
              if ("notification_rules" in saved) {
                onSaved?.(saved);
              }
            }}
          />
        ) : (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <RuleLine
                label={t("notificationRules.normal")}
                text={ruleWords(t, rules.normal, null)}
                testId="default-rule-normal"
              />
              <RuleLine
                label={t("notificationRules.important")}
                text={ruleWords(t, rules.important, null)}
                testId="default-rule-important"
              />
            </div>
            {canWrite && (
              <div>
                <Button
                  ref={editButton}
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => setEditing(true)}
                >
                  {t("notificationRules.edit")}
                </Button>
              </div>
            )}
            <p className="text-sm text-muted-foreground" data-testid="default-rules-note">
              {t("organization.defaultRules.note")}
            </p>
          </>
        )}
      </CardContent>
    </Card>
  );
}
