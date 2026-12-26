// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A Destination (C-13.FR-9, FR-10; C-11.FR-9; C-14.FR-2, FR-14; C-15.FR-1, FR-5, FR-10; C-22.FR-1, FR-3, FR-17;
// C-24.FR-3, FR-13): its messenger — a Bridge's as its Connection's bridge names it — health with the Broken banner,
// the banner of a template that keeps failing (C-15.FR-7), its Routes, and its form — Mattermost, Telegram, which shows
// the channel and the discussion group it found, a Bridge or Slack, which show the channel's name they found, or the
// outgoing webhook, followed by its Secrets and its Signing secret — read-only without destinations:write; "Check" with
// destinations:test for the types that have a Destination check, and "Delete" with destinations:write.
// The form keeps the version it was read at and sends it as If-Match: when the Destination changes elsewhere an
// untouched form takes the new version and says so, and a form with changes keeps them, and its save is refused (412)
// with the offer to reload. A new version with the same settings — a Secret or the Signing secret changed — becomes the
// form's version without a word, whether the form has changes or not. Health comes and goes without a reload: from the
// destination hint, and at once from a check's or a test's result. "Test" and "Preview" (C-16) close the page, with
// destinations:test; "Test" holds the step-by-step test too (C-42), whose run lasts while the page stays open, the
// Preview tab included, and whose first step reads the health again. The outgoing webhook's page has the tab
// "Request log" (C-23.FR-6), with the tab and its filters in the URL; the form stays mounted behind it, so that its
// changes last. A messenger Destination's requests are its Connection's, which the check and test panels and the Alert
// Group page link to.

import { useQueryClient } from "@tanstack/react-query";
import { Link, createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowLeftIcon } from "lucide-react";
import { useCallback, useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";

import { getListConnectionsQueryKey } from "../api/gen/endpoints/connections/connections";
import {
  getGetDestinationQueryKey,
  getGetDestinationQueryOptions,
  getListDestinationsQueryKey,
  updateDestination,
  useGetDestination,
} from "../api/gen/endpoints/destinations/destinations";
import type {
  BridgeDestination,
  Destination,
  MattermostDestination,
  SlackDestination,
  TelegramDestination,
  WebhookDestination,
} from "../api/gen/model";
import { RequirePermission, useCan } from "../components/app-shell";
import { BRIDGE_KIND } from "../components/bridge-destination-fields";
import { DestinationCheck } from "../components/destination-check";
import { DestinationDeleteDialog } from "../components/destination-delete-dialog";
import {
  type DestinationKind,
  DestinationForm,
  versionAction,
} from "../components/destination-form";
import { DestinationSecrets, refreshWebhook } from "../components/destination-secrets";
import { BrokenBanner, HealthBadge } from "../components/destination-health";
import { destinationMessengerName, useConnectionsById } from "../components/destination-label";
import { DestinationPreviewPanel } from "../components/destination-preview-panel";
import { DestinationProfilePreview } from "../components/destination-profile-preview";
import { DestinationTestPanel } from "../components/destination-test-panel";
import { PageTitle } from "../components/docs-link";
import { ManagedByBadge, ManagedByWarning } from "../components/managed-by";
import { MATTERMOST_KIND } from "../components/mattermost-destination-fields";
import { RequestLogTabs } from "../components/request-log";
import { type RequestLogSearch, requestLogSearchSchema } from "../components/request-log-search";
import { SigningSecret } from "../components/signing-secret";
import { SLACK_KIND } from "../components/slack-destination-fields";
import { StatusTabs } from "../components/status-tabs";
import { TELEGRAM_KIND } from "../components/telegram-destination-fields";
import { TemplateErrorBanner } from "../components/template-error-banner";
import { EXAMPLE, type PickedSource, TestSourcePicker } from "../components/test-source-picker";
import { Alert, AlertDescription } from "../components/ui/alert";
import { buttonVariants } from "../components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { WEBHOOK_KIND } from "../components/webhook-destination-fields";
import { problemText } from "../lib/api";
import { destinationDocs } from "../lib/docs";

export const Route = createFileRoute("/destinations/$destinationId")({
  validateSearch: requestLogSearchSchema,
  staticData: { shell: true },
  component: DestinationPage,
});

/** The types whose form is on this page. */
type Editable =
  | MattermostDestination
  | TelegramDestination
  | BridgeDestination
  | SlackDestination
  | WebhookDestination;

function isEditable(d: Destination): d is Editable {
  return (
    d.type === "mattermost" ||
    d.type === "telegram" ||
    d.type === "bridge" ||
    d.type === "slack" ||
    d.type === "webhook"
  );
}

/** The types with a Destination check; the outgoing webhook has none. */
function hasCheck(d: Destination): boolean {
  return d.type !== "webhook";
}

/** The version of the form: health is not part of it, so a change of health alone never replaces the form. */
function versionOf(d: Destination): string {
  return d.etag;
}

function EditForm<V>({
  current,
  kind,
  onDirtyChange,
  slackBot,
}: {
  current: Editable;
  kind: DestinationKind<V>;
  /** Tells the page whether the form has unsaved changes. */
  onDirtyChange: (dirty: boolean) => void;
  /** The bot of a Slack Destination's Connection, which the check names; undefined for another type. */
  slackBot?: string | null;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const canWrite = useCan("destinations:write");
  const canTest = useCan("destinations:test");
  const [base, setBase] = useState(current);
  const [dirty, setDirty] = useState(false);
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [replaced, setReplaced] = useState(false);
  const [reloadError, setReloadError] = useState<unknown>(null);
  // The form is mounted again only for a version it did not save itself: a newer one or a reload.
  const [formKey, setFormKey] = useState(0);
  // A newer version with the same settings — its Secrets or its Signing secret changed — is the form's version from now
  // on, changes or not; another newer version (another Admin, another tab) replaces an untouched form, which says so.
  const action = saving ? "same" : versionAction(kind, current, base, dirty);
  if (action === "adopt") {
    setBase(current);
  } else if (action === "replace") {
    setBase(current);
    setReplaced(true);
    setSaved(false);
    setFormKey((k) => k + 1);
  }
  return (
    <>
      {replaced && (
        <Alert data-testid="destination-replaced">
          <AlertDescription>{t("destinations.errors.changedElsewhere")}</AlertDescription>
        </Alert>
      )}
      {reloadError !== null && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">
            {problemText(t, reloadError)}
          </AlertDescription>
        </Alert>
      )}
      {canTest && hasCheck(current) && (
        <DestinationCheck destination={current} dirty={dirty} slackBot={slackBot} />
      )}
      <DestinationForm
        key={formKey}
        kind={kind}
        destination={base}
        latest={current}
        readOnly={!canWrite}
        submitLabel={t("common.save")}
        stale={versionOf(current) !== versionOf(base)}
        saved={saved}
        onDirtyChange={setDirty}
        save={async (input) => {
          setSaving(true);
          setSaved(false);
          try {
            await queryClient.cancelQueries({ queryKey: getGetDestinationQueryKey(base.id) });
            const updated = await updateDestination(base.id, input, {
              headers: { "If-Match": base.etag },
            });
            // A read that started before the save committed must not bring back the version it replaced.
            await queryClient.cancelQueries({ queryKey: getGetDestinationQueryKey(base.id) });
            queryClient.setQueryData(getGetDestinationQueryKey(updated.id), updated);
            void queryClient.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
            void queryClient.invalidateQueries({ queryKey: getListConnectionsQueryKey() });
            if (updated.type === "webhook") {
              // The new version is the ETag of the Secrets too.
              refreshWebhook(queryClient, updated.id);
            }
            if (!isEditable(updated)) {
              return undefined;
            }
            setDirty(false);
            setReplaced(false);
            setBase(updated);
            setSaved(true);
            return updated;
          } finally {
            setSaving(false);
          }
        }}
        onReload={() => {
          setReloadError(null);
          queryClient
            .fetchQuery({ ...getGetDestinationQueryOptions(base.id), staleTime: 0 })
            .then((fresh) => {
              if (isEditable(fresh)) {
                setDirty(false);
                setReplaced(false);
                setSaved(false);
                setBase(fresh);
                setFormKey((k) => k + 1);
              }
            })
            .catch((err: unknown) => setReloadError(err));
        }}
      />
    </>
  );
}

function RoutesOf({ destination }: { destination: Destination }) {
  const { t } = useTranslation();
  const canRoutes = useCan("routes:read");
  return (
    <section className="flex flex-col gap-1" data-testid="destination-routes">
      <h2 className="text-sm font-medium">{t("destinations.fields.routes")}</h2>
      {destination.routes.length === 0 ? (
        <p className="text-sm text-muted-foreground">{t("destinations.page.noRoutes")}</p>
      ) : (
        <ul className="flex flex-wrap gap-x-3 gap-y-1 text-sm">
          {destination.routes.map((r) => (
            <li key={r.id} className="wrap-anywhere">
              {canRoutes ? (
                <Link
                  to="/routes/$routeId"
                  params={{ routeId: r.id }}
                  className="text-primary underline-offset-4 hover:underline focus-visible:underline"
                >
                  {r.name}
                </Link>
              ) : (
                r.name
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** The Teams that name the Destination among their Destinations (C-26.FR-1). */
export function TeamsOf({ destination }: { destination: Destination }) {
  const { t } = useTranslation();
  const canTeams = useCan("teams:read");
  return (
    <section className="flex flex-col gap-1" data-testid="destination-teams">
      <h2 className="text-sm font-medium">{t("destinations.fields.teams")}</h2>
      {destination.teams.length === 0 ? (
        <p className="text-sm text-muted-foreground">{t("destinations.page.noTeams")}</p>
      ) : (
        <ul className="flex flex-wrap gap-x-3 gap-y-1 text-sm">
          {destination.teams.map((team) => (
            <li key={team.id} className="wrap-anywhere">
              {canTeams && !team.deleted ? (
                <Link
                  to="/teams/$teamId"
                  params={{ teamId: team.id }}
                  className="text-primary underline-offset-4 hover:underline focus-visible:underline"
                >
                  {team.name}
                </Link>
              ) : (
                team.name
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function RoutesAndTeams({ destination }: { destination: Destination }) {
  return (
    <div className="flex flex-col gap-3">
      <RoutesOf destination={destination} />
      <TeamsOf destination={destination} />
    </div>
  );
}

type TestTab = "test" | "preview";

const TEST_TABS: readonly TestTab[] = ["test", "preview"];

/**
 * "Test" and "Preview" (C-16.FR-1, FR-4), with destinations:test: one source for both, the result of the last test kept
 * while the preview shows, and the preview rendered once its tab was opened.
 */
function TestAndPreview({ destination, dirty }: { destination: Destination; dirty: boolean }) {
  const { t } = useTranslation();
  const panelId = useId();
  const [tab, setTab] = useState<TestTab>("test");
  const [previewOpened, setPreviewOpened] = useState(false);
  const [source, setSource] = useState<PickedSource>(EXAMPLE);
  // Set when either panel was refused because the chosen Alert Group is no longer offered; the selector says so until
  // another source is chosen.
  const [sourceGone, setSourceGone] = useState(false);
  const backToExample = useCallback(() => {
    setSource(EXAMPLE);
    setSourceGone(true);
  }, []);
  const pick = useCallback((picked: PickedSource) => {
    setSource(picked);
    setSourceGone(false);
  }, []);
  return (
    <Card data-testid="destination-test-preview">
      <CardHeader>
        <CardTitle>
          <h2>{t("destinationTest.title")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex min-w-0 flex-col gap-4">
        <StatusTabs
          tabs={TEST_TABS}
          value={tab}
          label={t("destinationTest.title")}
          panelId={panelId}
          labelOf={(x) =>
            x === "test" ? t("destinationTest.tabs.test") : t("destinationTest.tabs.preview")
          }
          onSelect={(x) => {
            setTab(x);
            if (x === "preview") {
              setPreviewOpened(true);
            }
          }}
        />
        <div
          id={panelId}
          role="tabpanel"
          aria-labelledby={`${panelId}-tab-${tab}`}
          className="flex min-w-0 flex-col gap-4"
        >
          <TestSourcePicker
            routeIds={destination.routes.map((r) => r.id)}
            value={source}
            onChange={pick}
            gone={sourceGone}
          />
          <div hidden={tab !== "test"}>
            <DestinationTestPanel
              destination={destination}
              source={source}
              dirty={dirty}
              onSourceGone={backToExample}
            />
          </div>
          {previewOpened && (
            <div hidden={tab !== "preview"}>
              <DestinationPreviewPanel
                destination={destination}
                source={source}
                onSourceGone={backToExample}
              />
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}

function DestinationView({ destinationId }: { destinationId: string }) {
  const { t } = useTranslation();
  const canWrite = useCan("destinations:write");
  const canTest = useCan("destinations:test");
  const [dirty, setDirty] = useState(false);
  // A Destination being deleted is read no more: the read would answer 404.
  const [deleting, setDeleting] = useState(false);
  const query = useGetDestination(destinationId, { query: { enabled: !deleting } });
  const destination = query.data;
  const connections = useConnectionsById();
  const connection =
    destination === undefined || destination.type === "webhook"
      ? undefined
      : connections.get(destination.connection_id);
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const onSearch = (patch: Partial<RequestLogSearch>) =>
    void navigate({ search: (prev) => ({ ...prev, ...patch }), replace: true });
  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-col gap-2">
        <Link
          to="/destinations"
          className={buttonVariants({ variant: "link", className: "w-fit px-0" })}
        >
          <ArrowLeftIcon aria-hidden="true" />
          {t("destinations.title")}
        </Link>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 flex-col gap-1">
            <PageTitle
              docs={destination === undefined ? "page.destinations" : destinationDocs(destination)}
            >
              {destination?.name ?? t("destinations.edit.title")}
            </PageTitle>
            {destination !== undefined && (
              <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
                <span className="wrap-anywhere" data-testid="destination-type">
                  {destinationMessengerName(t, destination.type, connection)}
                </span>
                <HealthBadge health={destination.health} />
                <ManagedByBadge tool={destination.managed_by} />
              </p>
            )}
          </div>
          {/* Outside the form, which a newer version replaces; Delete sends the version read last. */}
          {canWrite && destination !== undefined && (
            <DestinationDeleteDialog destination={destination} onDeletingChange={setDeleting} />
          )}
        </div>
      </div>
      {destination === undefined ? (
        <p className="text-sm text-muted-foreground" role="status">
          {query.isError ? problemText(t, query.error) : t("common.loading")}
        </p>
      ) : (
        <>
          <div role="status" aria-live="polite" className="empty:hidden">
            <BrokenBanner health={destination.health} />
          </div>
          {destination.template_error && <TemplateErrorBanner state={destination.template_error} />}
          <ManagedByWarning object="destination" tool={destination.managed_by} />
          {destination.type === "webhook" ? (
            <RequestLogTabs
              search={search}
              onSearch={onSearch}
              scope={{ destination: destination.id }}
            >
              <RoutesAndTeams destination={destination} />
              <EditForm current={destination} kind={WEBHOOK_KIND} onDirtyChange={setDirty} />
              <DestinationSecrets destinationId={destination.id} />
              <SigningSecret destination={destination} />
              {canTest && (
                <TestAndPreview key={destination.id} destination={destination} dirty={dirty} />
              )}
            </RequestLogTabs>
          ) : (
            <>
              <RoutesAndTeams destination={destination} />
              {destination.type === "mattermost" ? (
                <EditForm current={destination} kind={MATTERMOST_KIND} onDirtyChange={setDirty} />
              ) : destination.type === "telegram" ? (
                <EditForm current={destination} kind={TELEGRAM_KIND} onDirtyChange={setDirty} />
              ) : destination.type === "bridge" ? (
                <EditForm current={destination} kind={BRIDGE_KIND} onDirtyChange={setDirty} />
              ) : destination.type === "slack" ? (
                <EditForm
                  current={destination}
                  kind={SLACK_KIND}
                  onDirtyChange={setDirty}
                  slackBot={connection?.type === "slack" ? connection.bot_name : null}
                />
              ) : null}
              <DestinationProfilePreview
                destination={destination}
                dirty={dirty}
                readError={query.error}
              />
              {canTest && (
                <TestAndPreview key={destination.id} destination={destination} dirty={dirty} />
              )}
            </>
          )}
        </>
      )}
    </div>
  );
}

function DestinationPage() {
  const { destinationId } = Route.useParams();
  return (
    <RequirePermission permission="destinations:read">
      <DestinationView destinationId={destinationId} />
    </RequirePermission>
  );
}
