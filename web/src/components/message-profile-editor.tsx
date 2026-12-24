// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The saved parent and the editable common layer stay pinned while the editor
// is open. Selecting a Route as preview context never changes the save target.
import { hashKey, type QueryKey, useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useController, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";

import { useGetMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import type { Route } from "../api/gen/model";
import { isApiError, isStale } from "../lib/api";
import {
  DestinationChanged,
  type Parents,
  refreshParents,
  saveOrder,
  useProfileCheck,
} from "../lib/message-profile-requests";
import {
  type EditorDraft,
  type Sample,
  addBlock,
  assignedProfile,
  editableBlocks,
  editSettings,
  editorDraft,
  hasOrder,
  moveBlock,
  referencedBlock,
  removeBlock,
  resetOrder,
  rootDraft,
  structure,
} from "../lib/message-profile-state";
import { draftIssue, issueText, serverIssue } from "../lib/message-profile-validation";
import {
  blockName,
  needsLinkRules,
  profileReadData,
  profileUnsupported,
  referencesRules,
  useMessageProfilesReady,
  useProfileCatalogue,
} from "../lib/message-profiles";
import { NoPermission, useCan } from "./app-shell";
import { ManagedByBadge, ManagedByWarning } from "./managed-by";
import { MessageBlockActions } from "./message-block-actions";
import { MessageBlockProperties } from "./message-block-properties";
import { MessageBlockTree } from "./message-block-tree";
import { MessageProfilePreview, ProfileIssues, useProfilePreview } from "./message-profile-preview";
import { MessageProfileReadError } from "./message-profile-read-error";
import { MessageProfileSample, formats, useProfileSample } from "./message-profile-sample";
import { MessageProfileTest } from "./message-profile-test";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";
import { cn } from "./ui/utils";

type Entry =
  | { profileId: string; route?: never; routeKey?: never }
  | { route: Route; routeKey?: QueryKey; profileId?: never };

export function MessageProfileEditor({ profileId, route, routeKey }: Entry) {
  const { t } = useTranslation();
  const ready = useMessageProfilesReady();
  const canRead = useCan("message-profiles:read");
  const canReadRoutes = useCan("routes:read");
  const allowed = canRead && (!route || canReadRoutes);
  const supported = ready === true && (!route || route.message_profile !== undefined);
  const catalogue = useProfileCatalogue(allowed && supported);
  if (!allowed) return <NoPermission />;
  if (ready === undefined) return <p role="status">{t("common.loading")}</p>;
  if (!supported) return <p role="status">{t("messageProfiles.unavailable")}</p>;
  const data = profileReadData(catalogue);
  if (!data)
    return catalogue.isError ? (
      <MessageProfileReadError read={catalogue} />
    ) : (
      <p role="status">{t("common.loading")}</p>
    );
  const defaultId = data.default_message_profile_id;
  const id = route ? assignedProfile(route, defaultId) : profileId;
  if (!id) return <p role="status">{t("messageProfiles.unavailable")}</p>;
  return (
    <>
      {catalogue.isError && <MessageProfileReadError read={catalogue} />}
      <ReadProfile
        key={route?.id ?? id}
        id={id}
        route={route}
        routeKey={routeKey}
        defaultId={defaultId}
      />
    </>
  );
}

function ReadProfile({
  id,
  route,
  routeKey,
  defaultId,
}: {
  id: string;
  route?: Route;
  routeKey?: QueryKey;
  defaultId: string;
}) {
  const { t } = useTranslation();
  const [original] = useState(id);
  const read = useGetMessageProfile(original, {
    query: { retry: false, enabled: (q) => !profileUnsupported(q.state.error) },
  });
  const profile = profileReadData(read);
  if (!profile)
    return read.isError ? (
      <MessageProfileReadError read={read} />
    ) : (
      <p role="status">{t("common.loading")}</p>
    );
  return (
    <>
      {read.isError && <MessageProfileReadError read={read} />}
      <Editor
        profile={profile}
        profileKey={read.queryKey}
        route={route}
        routeKey={routeKey}
        defaultId={defaultId}
      />
    </>
  );
}

type Panel = "structure" | "properties" | "preview";

function Editor({
  profile,
  profileKey,
  route,
  routeKey,
  defaultId,
}: Parents & { defaultId: string }) {
  const { t, i18n } = useTranslation();
  const client = useQueryClient();
  const [base, setBase] = useState<Parents>({ profile, route });
  // Register the draft as one field. Stable block IDs identify each edit and
  // server error even when a move changes the order of the array.
  const { control, reset } = useForm<{ draft: EditorDraft }>({
    defaultValues: { draft: editorDraft(profile, route) },
  });
  const {
    field: { value: draft, onChange: setDraft },
  } = useController({ name: "draft", control });
  const [context, setContext] = useState<Route>();
  const [selection, setSelection] = useState(profile.document.blocks[0]?.id ?? "");
  const [panel, setPanel] = useState<Panel>("structure");
  const [conflict, setConflict] = useState(false);
  const [sample, setSample] = useState<Sample>({
    channel: "mattermost",
    language: route?.policy.language ?? (i18n.language === "ru" ? "ru" : "en"),
    destinationId: "",
    groupId: "",
  });
  const canEditProfile = useCan("message-profiles:write");
  const canEditRoute = useCan("routes:write");
  const canReadRoutes = useCan("routes:read");
  const canReadRules = useCan("link-rules:read");
  const canPreview = useCan("templates:preview");
  const canTest = useCan("destinations:test");
  const routes = useListRoutes(undefined, {
    query: { enabled: canReadRoutes && !route, retry: false },
  });
  const assignments = canReadRoutes ? profileReadData(routes)?.items : undefined;
  const linked = assignments?.filter((r) => assignedProfile(r, defaultId) === profile.id) ?? [];
  const view = base.route ?? (canReadRoutes ? context : undefined);
  const current = route ?? (context && linked.find((r) => r.id === context.id));
  const changed =
    profile.etag !== base.profile.etag ||
    (!!view &&
      (!current ||
        current.etag !== view.etag ||
        assignedProfile(current, defaultId) !== base.profile.id));
  const stale = conflict || changed;
  const dirty = hashKey([draft]) !== hashKey([editorDraft(base.profile, base.route)]);
  const active = {
    ...draft,
    local: base.route ? draft.local : view?.message_profile?.route_override,
  };
  const parents = { profile: base.profile, profileKey, route: view, routeKey };
  const needsRules =
    needsLinkRules(active.document) ||
    (!!active.local && referencesRules(active.local)) ||
    Object.values(view?.message_profile?.route_channels ?? {}).some(referencesRules);
  const permitted = !needsRules || canReadRules;
  const editable =
    permitted && (route ? canEditRoute : canEditProfile && profile.system_key === null);
  const previewAllowed = canPreview && permitted;
  const choices = useProfileSample(previewAllowed, sample, view);
  const request = rootDraft(base.profile, active, sample, view);
  const localIssue = draftIssue(active, view, route ? "route" : "profile");
  const preview = useProfilePreview(request, choices.available && !stale && !localIssue);
  const clearDestination = () =>
    setSample({ ...sample, destinationId: null, destinationEtag: undefined });
  const invalidTarget = choices.targetMissing || preview.error instanceof DestinationChanged;
  if (sample.destinationId && invalidTarget) clearDestination();
  const outdated = stale || isStale(preview.error);
  const refused = isApiError(preview.error) && preview.error.status === 422;
  // A background read can observe a newer parent while an older check is
  // still in flight. Its response must no longer authorize a write.
  const beginCheck = useProfileCheck(
    editable && !localIssue && !outdated && !refused && !profileUnsupported(preview.error),
  );
  const save = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (signal: AbortSignal) => saveOrder(client, parents, draft, !!base.route, signal),
    onSuccess: (updated) => {
      const savedRoute = base.route ? updated.route : undefined;
      setBase({ profile: updated.profile, route: savedRoute });
      reset({ draft: editorDraft(updated.profile, savedRoute) });
    },
    onError: (error) => {
      if (isStale(error)) {
        setConflict(true);
        refreshParents(client, parents);
      }
    },
  });
  const held = isApiError(save.error) && save.error.code === "profile_impact_required";
  const issue =
    localIssue ?? serverIssue(save.error, request) ?? serverIssue(preview.error, request);
  const effective = preview.result ?? structure(active, view, sample.channel);
  const invalidBlock = effective.blocks.find((item) => item.id === issue?.id);
  const block = effective.blocks.find((b) => b.id === selection) ?? effective.blocks[0];
  const source = effective.sources.find((s) => s.id === block?.id);
  const selected = block?.id ?? "";
  const common = editableBlocks(draft, !!route, sample.channel);
  const target = route ? structure(draft, undefined, sample.channel) : structure(draft);
  const edited = common.find((item) => item.id === selected);
  const editedSource = target.sources.find((item) => item.id === edited?.id);
  const update = (next: typeof draft) => {
    if (save.isPending || !editable || held || outdated || next === draft) return;
    save.reset();
    setDraft(next);
  };
  const blocker = useBlocker({
    shouldBlockFn: () => dirty,
    enableBeforeUnload: dirty,
    withResolver: true,
  });
  const panels = useRef<HTMLDivElement>(null);
  const inspect = (id: string) => {
    setSelection(id);
    setPanel("properties");
    requestAnimationFrame(() => {
      const panelNode = panels.current?.querySelector<HTMLElement>("#profile-properties");
      const field =
        panelNode?.querySelector<HTMLElement>('textarea[aria-invalid="true"]') ??
        panelNode?.querySelector<HTMLElement>('[aria-invalid="true"]') ??
        panelNode?.querySelector<HTMLElement>("select, input, textarea");
      field?.focus();
    });
  };
  useEffect(() => {
    // Only scroll inside a visible panel. Switching panels without changing
    // selection leaves each scroll position intact.
    for (const item of panels.current?.querySelectorAll<HTMLElement>(
      `[data-block="${CSS.escape(selected)}"][aria-pressed="true"]`,
    ) ?? []) {
      const area = item.closest<HTMLElement>("[data-editor-panel]");
      if (!area || !area.clientHeight) continue;
      const rect = item.getBoundingClientRect();
      const bounds = area.getBoundingClientRect();
      if (rect.top < bounds.top || rect.bottom > bounds.bottom) {
        area.scrollTop +=
          rect.top - bounds.top - Math.max(0, (area.clientHeight - rect.height) / 2);
      }
    }
  }, [panels, selected]);
  const titles = {
    structure: t("profileEditor.structure"),
    properties: t("profileEditor.properties"),
    preview: t("profileEditor.preview"),
  };
  const area = (name: Panel) =>
    cn(
      "min-w-0 overflow-y-auto rounded-xl border bg-card p-4 lg:block",
      panel !== name && "hidden",
    );
  const disabled =
    save.isPending ||
    outdated ||
    held ||
    profileUnsupported(save.error) ||
    profileUnsupported(preview.error);
  return (
    <div className="flex min-w-0 flex-col gap-4" data-testid="profile-editor">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            {route ? (
              <h2 className="text-xl font-semibold wrap-anywhere">{profile.name}</h2>
            ) : (
              <h1 className="text-2xl font-semibold wrap-anywhere">{profile.name}</h1>
            )}
            <ManagedByBadge tool={route ? route.managed_by : profile.managed_by} />
          </div>
          <p
            className="min-w-0 text-sm wrap-anywhere text-muted-foreground"
            data-testid="profile-scope"
          >
            {route
              ? t("profileEditor.routeScope", { name: route.name })
              : t("profileEditor.profileScope", { name: profile.name })}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {route && (
            <Link
              className="text-sm text-primary underline"
              to="/message-profiles/$profileId"
              params={{ profileId: profile.id }}
            >
              {t("profileEditor.openProfile")}
            </Link>
          )}
          {dirty && <span className="text-sm">{t("profileEditor.unsaved")}</span>}
          {save.isSuccess && !dirty && (
            <span role="status" className="text-sm">
              {t("common.saved")}
            </span>
          )}
          {editable && (
            <Button
              type="button"
              data-testid="profile-save"
              disabled={!dirty || disabled || !!issue || refused}
              onClick={() => save.mutate(beginCheck())}
            >
              {t("common.save")}
            </Button>
          )}
        </div>
      </div>
      {editable && (
        <ManagedByWarning
          object={route ? "route" : "messageProfile"}
          tool={route ? route.managed_by : profile.managed_by}
        />
      )}
      {outdated && (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-sm text-destructive">
          {t("profileEditor.changed")}
          <Button variant="outline" type="button" onClick={() => window.location.reload()}>
            {t("common.reload")}
          </Button>
        </div>
      )}
      {save.isError && !outdated && <ProfileIssues error={save.error} />}
      {issue && !outdated && (
        <div
          className="flex min-w-0 flex-wrap items-center gap-2 text-sm wrap-anywhere text-destructive"
          aria-live="polite"
        >
          {invalidBlock && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-auto max-w-full whitespace-normal"
              onClick={() => inspect(invalidBlock.id)}
            >
              {t("blockOptions.review", { name: blockName(t, invalidBlock) })}
            </Button>
          )}
          <span>{issueText(t, issue)}</span>
        </div>
      )}
      {!route && canReadRoutes && (
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <Label htmlFor="profile-route">{t("profileEditor.context")}</Label>
          <NativeSelect
            className="w-full min-w-0 sm:max-w-sm"
            id="profile-route"
            value={context?.id ?? ""}
            disabled={save.isPending}
            onChange={(event) => {
              const next = linked.find((r) => r.id === event.target.value);
              setContext(next);
              setSample({ ...sample, groupId: "", destinationId: "", destinationEtag: undefined });
            }}
          >
            <NativeSelectOption value="">{t("profileEditor.noRoute")}</NativeSelectOption>
            {context && !current && (
              <NativeSelectOption value={context.id} disabled>
                {t("profileEditor.unavailable")}
              </NativeSelectOption>
            )}
            {linked.map((r) => (
              <NativeSelectOption key={r.id} value={r.id}>
                {r.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          {current && (
            <Link
              className="text-sm text-primary underline"
              to="/routes/$routeId/message-layout"
              params={{ routeId: current.id }}
              search={{ profile: true }}
            >
              {t("profileEditor.openRoute")}
            </Link>
          )}
          {routes.isError && (
            <p role="alert" className="text-sm">
              {t("messageProfiles.usageUnavailable")}
            </p>
          )}
        </div>
      )}
      <div
        className="flex flex-wrap gap-1 lg:hidden"
        role="group"
        aria-label={t("profileEditor.panels")}
      >
        {(["structure", "properties", "preview"] as const).map((name) => (
          <Button
            key={name}
            size="sm"
            type="button"
            variant={panel === name ? "default" : "outline"}
            aria-pressed={panel === name}
            aria-controls={`profile-${name}`}
            onClick={() => setPanel(name)}
          >
            {titles[name]}
          </Button>
        ))}
      </div>
      <div
        ref={panels}
        className="grid h-[clamp(22rem,66dvh,54rem)] min-w-0 grid-rows-[minmax(0,1fr)] gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1.4fr)]"
      >
        <section
          id="profile-structure"
          data-editor-panel="structure"
          aria-labelledby="profile-structure-title"
          className={area("structure")}
        >
          <h2 id="profile-structure-title" className="mb-3 font-semibold">
            {titles.structure}
          </h2>
          {!route && editable && !disabled && (
            <MessageBlockActions
              document={draft.document}
              onAdd={(added) => {
                update(addBlock(draft, added));
                inspect(added.id);
              }}
            />
          )}
          {route && editable && hasOrder(draft.local) && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="mb-2 max-w-full whitespace-normal"
              disabled={disabled}
              onClick={() => update(resetOrder(draft))}
            >
              {t("profileEditor.resetOrder")}
            </Button>
          )}
          <MessageBlockTree
            blocks={common}
            selected={selected}
            preview={effective.blocks}
            editable={editable && !disabled}
            onSelect={setSelection}
            onMove={(id, offset) => {
              setSelection(id);
              update(moveBlock(draft, !!route, id, offset, sample.channel));
            }}
          />
        </section>
        <section
          id="profile-properties"
          data-editor-panel="properties"
          aria-labelledby="profile-properties-title"
          className={area("properties")}
        >
          <h2 id="profile-properties-title" className="mb-3 font-semibold">
            {titles.properties}
          </h2>
          {block && source && (
            <MessageBlockProperties
              key={selected}
              block={edited ?? block}
              source={editedSource ?? source}
              preview={block}
              previewSource={source}
              layer={route ? "route" : "profile"}
              disabled={disabled}
              issue={issue?.id === selected ? issue : undefined}
              canReadRules={canReadRules}
              change={
                editable && edited
                  ? (patch) => update(editSettings(draft, !!route, selected, patch))
                  : undefined
              }
              referenced={referencedBlock(draft.document, selected)}
              onRemove={
                route
                  ? undefined
                  : () => {
                      const next = removeBlock(draft, selected);
                      if (next === draft) return;
                      update(next);
                      const index = draft.document.blocks.findIndex(
                        (entry) => entry.id === selected,
                      );
                      const neighbor = next.document.blocks[index] ?? next.document.blocks.at(-1);
                      if (neighbor) inspect(neighbor.id);
                    }
              }
            />
          )}
        </section>
        <section
          id="profile-preview"
          data-editor-panel="preview"
          aria-labelledby="profile-preview-title"
          className={area("preview")}
        >
          <h2 id="profile-preview-title" className="mb-3 font-semibold">
            {titles.preview}
          </h2>
          {previewAllowed ? (
            <div className="grid min-w-0 gap-3">
              <MessageProfileSample value={sample} choices={choices} onChange={setSample} />
              <div
                id="profile-output"
                role="tabpanel"
                aria-labelledby={`profile-channel-tab-${formats[sample.channel]}`}
              >
                {outdated ? null : localIssue ? (
                  <p className="text-sm text-muted-foreground">{t("blockOptions.previewPaused")}</p>
                ) : !choices.available ? (
                  <p role="status">{t("profileEditor.unavailable")}</p>
                ) : preview.error ? (
                  <ProfileIssues error={preview.error} />
                ) : preview.result ? (
                  <MessageProfilePreview
                    result={preview.result}
                    selected={selected}
                    onSelect={setSelection}
                  />
                ) : (
                  <p role="status">{t("common.loading")}</p>
                )}
              </div>
              {canTest && choices.destination && preview.result && !disabled && !issue && (
                <MessageProfileTest
                  key={JSON.stringify(request)}
                  parents={parents}
                  draft={request}
                  target={choices.destination}
                  onDestinationChanged={clearDestination}
                  onStale={() => setConflict(true)}
                />
              )}
            </div>
          ) : (
            <p className="text-sm text-muted-foreground">{t("profileEditor.denied")}</p>
          )}
        </section>
      </div>
      <Dialog
        open={blocker.status === "blocked"}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
      >
        <DialogContent closeLabel={t("common.close")}>
          <DialogHeader>
            <DialogTitle>{t("routes.messageLayout.leave.title")}</DialogTitle>
            <DialogDescription>{t("profileEditor.leave")}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" type="button" onClick={() => blocker.reset?.()}>
              {t("routes.messageLayout.leave.stay")}
            </Button>
            <Button variant="destructive" type="button" onClick={() => blocker.proceed?.()}>
              {t("routes.messageLayout.leave.leave")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
