// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The message layout editor of a Route (C-38 UI, FR-15), a page of its own under the Route, opened from the Route's
// "Message" → "Message layout": "Message layout · Route {name}" with the hint "Applies to every Destination of the
// Route", then the editor. Every User with routes:read sees it; routes:write edits it. A read of the Route that fails
// while the editor shows what was read keeps the editor and says why.

import { Link, createFileRoute } from "@tanstack/react-router";
import { ArrowLeftIcon } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useGetRoute } from "../api/gen/endpoints/routes/routes";
import { RequirePermission } from "../components/app-shell";
import { PageTitle } from "../components/docs-link";
import { MessageLayoutEditor, PAGE_TITLE_ID } from "../components/message-layout-editor";
import { Alert, AlertDescription } from "../components/ui/alert";
import { buttonVariants } from "../components/ui/button";
import { problemText } from "../lib/api";

export const Route = createFileRoute("/routes/$routeId_/message-layout")({
  staticData: { shell: true },
  component: MessageLayoutRoute,
});

export function MessageLayoutPage({ routeId }: { routeId: string }) {
  const { t } = useTranslation();
  const query = useGetRoute(routeId);
  const route = query.data;
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <div className="flex min-w-0 flex-col gap-2">
        <Link
          to="/routes/$routeId"
          params={{ routeId }}
          className={buttonVariants({
            variant: "link",
            className: "h-auto w-fit max-w-full px-0 whitespace-normal",
          })}
        >
          <ArrowLeftIcon aria-hidden="true" />
          <span className="min-w-0 wrap-anywhere">{route?.name ?? t("routes.edit.title")}</span>
        </Link>
        <PageTitle docs="page.message_layout" id={PAGE_TITLE_ID}>
          {route === undefined
            ? t("routes.messageLayout.title")
            : t("routes.messageLayout.pageTitle", { name: route.name })}
        </PageTitle>
        <p className="text-sm text-muted-foreground" data-testid="message-layout-hint">
          {t("routes.messageLayout.hint")}
        </p>
      </div>
      {query.isError && route !== undefined && (
        <Alert variant="destructive" data-testid="route-read-error">
          <AlertDescription className="text-current">
            {problemText(t, query.error)}
          </AlertDescription>
        </Alert>
      )}
      {route === undefined ? (
        <p className="text-sm text-muted-foreground" role="status">
          {query.isError ? problemText(t, query.error) : t("common.loading")}
        </p>
      ) : (
        <MessageLayoutEditor current={route} />
      )}
    </div>
  );
}

function MessageLayoutRoute() {
  const { routeId } = Route.useParams();
  return (
    <RequirePermission permission="routes:read">
      <MessageLayoutPage routeId={routeId} />
    </RequirePermission>
  );
}
