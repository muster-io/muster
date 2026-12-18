// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The notices of the Alert Group page (C-09.FR-5, FR-7, FR-14, FR-16): the texts of reference.md for an Unclaimed Alert
// Group (C-17.FR-3), Alerts still firing after a manual resolve, a Replacement, details removed by retention, and an
// Alert Group firing again after a manual resolve of another one, linked to it through a search by its number. The
// Replacement notice ends with "How to fix", to the Instance labels that cause it. An attached Alert Group has the
// notice "This Alert Group is attached to #{M} and follows its status." with the link to its main Alert Group and
// "Detach" where allowed_commands offers it (C-37.FR-12); a Detach that is refused says why under it.

import { useIsMutating } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { InfoIcon, Link2Icon, TriangleAlertIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Trans, useTranslation } from "react-i18next";

import type { AlertGroup, AlertGroupNotice } from "../api/gen/model";
import { commandKey, useCommand } from "../lib/commands";
import { RefusalMessage } from "./command-buttons";
import { DocsLink, PageLearnMore } from "./docs-link";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";

function Notice({
  tone,
  kind,
  fix,
  children,
}: {
  tone: "warning" | "info";
  kind: string;
  /** The "How to fix" link at the end of the notice's line, if it has one. */
  fix?: ReactNode;
  children: ReactNode;
}) {
  const Icon = tone === "warning" ? TriangleAlertIcon : InfoIcon;
  return (
    <Alert role="note" data-testid={`notice-${kind}`}>
      <Icon aria-hidden="true" />
      <AlertDescription className="wrap-anywhere text-foreground">
        {children}
        {fix !== undefined && <> {fix}</>}
      </AlertDescription>
    </Alert>
  );
}

const CODE = "rounded bg-muted px-1 font-mono text-xs";

/** A label name as code; it ignores the children Trans gives it, so that the name never passes through the text. */
function LabelName({ name }: { name: string }) {
  return <code className={CODE}>{name}</code>;
}

function NoticeText({ notice }: { notice: AlertGroupNotice }) {
  const { t } = useTranslation();
  switch (notice.kind) {
    case "alerts_still_firing":
      return t("alertGroups.notices.stillFiring", { count: notice.count ?? 0 });
    case "replacement":
      return (
        // The label goes in as an element, never into the text that Trans parses.
        <Trans
          i18nKey="alertGroups.notices.replacement"
          components={{
            label: <LabelName name={notice.label ?? ""} />,
            code: <code className={CODE} />,
          }}
        />
      );
    case "details_removed":
      return t("alertGroups.notices.detailsRemoved", {
        period: t("alertGroups.notices.days", { count: notice.retention_days ?? 0 }),
      });
    case "firing_again_after_manual_resolve": {
      const number = notice.resolved_number ?? 0;
      return (
        <Trans
          i18nKey="alertGroups.notices.firingAgain"
          values={{ number }}
          components={{
            link: (
              <Link
                to="/alert-groups"
                search={{ q: `#${number}`, tab: "all" }}
                className="font-medium text-primary underline-offset-4 hover:underline focus-visible:underline"
              />
            ),
          }}
        />
      );
    }
    default:
      // A notice of a later version of the server, which this page has no text for.
      return null;
  }
}

const LINK = "font-medium text-primary underline-offset-4 hover:underline focus-visible:underline";

/** The notice of an attached Alert Group: it follows its main Alert Group, linked, with "Detach"; nothing otherwise. */
export function AttachedNotice({
  group,
}: {
  group: Pick<AlertGroup, "id" | "attached_to" | "allowed_commands">;
}) {
  const { t } = useTranslation();
  const detach = useCommand(group.id);
  // The button waits while any Command of the Alert Group is under way, so that nothing is sent twice.
  const busy = useIsMutating({ mutationKey: commandKey(group.id) }) > 0;
  const main = group.attached_to;
  if (!main) {
    return null;
  }
  const canDetach = group.allowed_commands.includes("detach");
  return (
    <Alert role="note" data-testid="notice-attached">
      <Link2Icon aria-hidden="true" />
      <AlertDescription className="flex min-w-0 flex-col items-start gap-2 text-foreground">
        <span className="wrap-anywhere" data-testid="notice-attached-text">
          <Trans
            i18nKey="alertGroups.notices.attached"
            values={{ number: main.number }}
            components={{
              groupLink: (
                <Link
                  to="/alert-groups/$alertGroupId"
                  params={{ alertGroupId: main.id }}
                  className={LINK}
                />
              ),
            }}
          />
        </span>
        <PageLearnMore to="page.attach_detach" />
        {canDetach && (
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            aria-busy={busy}
            onClick={() => {
              if (!busy) {
                detach.mutate({ command: "detach", main: main.id });
              }
            }}
            data-testid="notice-detach"
          >
            {t("commands.buttons.detach")}
          </Button>
        )}
        {detach.isError && (
          <p className="text-destructive wrap-anywhere" role="alert" data-testid="command-refusal">
            <RefusalMessage error={detach.error} />
          </p>
        )}
      </AlertDescription>
    </Alert>
  );
}

export function AlertGroupNotices({
  notices,
  unclaimed = false,
}: {
  notices: readonly AlertGroupNotice[];
  /** The Alert Group is Unclaimed: "⚠ Nobody has taken this" comes first. */
  unclaimed?: boolean;
}) {
  const { t } = useTranslation();
  if (notices.length === 0 && !unclaimed) {
    return null;
  }
  return (
    <div className="flex flex-col gap-2" data-testid="alert-group-notices">
      {unclaimed && (
        <Notice kind="unclaimed" tone="warning">
          {t("alertGroups.notices.unclaimed")}
        </Notice>
      )}
      {notices.map((n) => (
        <Notice
          key={n.kind}
          kind={n.kind}
          tone={n.kind === "details_removed" || n.kind === "replacement" ? "info" : "warning"}
          fix={
            n.kind === "replacement" ? (
              <DocsLink
                to="fix.replacement"
                kind="how_to_fix"
                about={t("docs.fixes.replacement")}
              />
            ) : undefined
          }
        >
          <NoticeText notice={n} />
        </Notice>
      ))}
    </div>
  );
}
