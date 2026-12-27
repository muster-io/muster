// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The saved parent and the edited layers stay pinned while the editor
// is open. Selecting a Route as preview context never changes the save target.
import { hashKey, type QueryKey, useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useController, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";

import { useGetMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import type { Route } from "../api/gen/model";
import { isApiError, isStale, useSession } from "../lib/api";
import { editLayer } from "../lib/message-profile-layers";
import {
  DestinationChanged,
  type Parents,
  type SubmittedOrder,
  refreshParents,
  saveOrder,
  useProfileCheck,
} from "../lib/message-profile-requests";
import {
  type EditorDraft,
  type Sample,
  assignedProfile,
  editorDraft,
  hasOrder,
  rootDraft,
  routeOrderInput,
  structure,
  threadStyle,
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
import { PageTitle } from "./docs-link";
import { ManagedByBadge, ManagedByWarning } from "./managed-by";
import { MessageBlockActions } from "./message-block-actions";
import { MessageBlockProperties } from "./message-block-properties";
import { MessageBlockTree } from "./message-block-tree";
import { MessageProfileOverrides } from "./message-profile-overrides";
import { MessageProfileImpact } from "./message-profile-impact";
import { MessageProfilePreview, ProfileIssues } from "./message-profile-preview";
import {
  MessagePreviewControls,
  PreviewMode,
  useInteractivePreview,
  usePreviewFields,
} from "./message-preview-controls";
import { MessageProfileReadError } from "./message-profile-read-error";
import {
  MessageProfileSample,
  ProfileDestination,
  formats,
  useProfileSample,
} from "./message-profile-sample";
import { MessageProfileTest } from "./message-profile-test";
import { MessageTestPanel } from "./message-test-panel";
import { MessageTemplateTransfer } from "./message-template-transfer";
import { MessageThreadStyle } from "./message-thread-style";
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
  const session = useSession();
  const [revision, setRevision] = useState(0);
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
        key={[session?.user.id, route?.id ?? id, revision].join("/")}
        restart={() => setRevision((value) => value + 1)}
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
  restart,
  route,
  routeKey,
  defaultId,
}: {
  id: string;
  restart: () => void;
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
        restart={restart}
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
  restart,
  profile,
  profileKey,
  route,
  routeKey,
  defaultId,
}: Parents & { defaultId: string; restart: () => void }) {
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
  const [effectiveRoute, setEffectiveRoute] = useState(true);
  const form = usePreviewFields();
  const original = form.input.source === "original";
  const [selection, setSelection] = useState(profile.document.blocks[0]?.id ?? "");
  const [panel, setPanel] = useState<Panel>("structure");
  const [channelOnly, setChannelOnly] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [removing, setRemoving] = useState<string>();
  const [initialSample] = useState<Sample>({
    channel: "mattermost",
    language: route?.policy.language ?? (i18n.language === "ru" ? "ru" : "en"),
    destinationId: "",
    groupId: "",
  });
  const [sample, setSample] = useState(initialSample);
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
    Object.values(active.channels ?? view?.message_profile?.route_channels ?? {}).some(
      referencesRules,
    );
  const permitted = !needsRules || canReadRules;
  const editable =
    permitted && (route ? canEditRoute : canEditProfile && profile.system_key === null);
  const previewAllowed = canPreview && permitted;
  const choices = useProfileSample(previewAllowed, sample, view, original);
  const transferAllowed =
    original &&
    effectiveRoute &&
    previewAllowed &&
    !choices.groupMissing &&
    !choices.timeline.missing;
  const previewRoute = route && !effectiveRoute ? undefined : view;
  const root = rootDraft(base.profile, active, sample, previewRoute);
  const layer = route
    ? channelOnly
      ? "route_channel"
      : "route"
    : channelOnly
      ? "profile_channel"
      : "profile";
  const localIssue = draftIssue(active, view, layer);
  const preview = useInteractivePreview(
    form,
    root,
    choices.available && !stale && !localIssue,
    sample,
  );
  const { request } = preview;
  const clearDestination = () =>
    setSample({ ...sample, destinationId: null, destinationEtag: undefined });
  const invalidTarget = choices.targetMissing || preview.error instanceof DestinationChanged;
  if (sample.destinationId && invalidTarget) clearDestination();
  const outdated = stale || isStale(preview.error);
  const refused =
    isApiError(preview.error) &&
    preview.error.status === 422 &&
    !preview.error.errors?.every(
      ({ pointer }) => pointer.startsWith("/source/") || pointer.startsWith("/simulation/"),
    );
  // A background read can observe a newer parent while an older check is
  // still in flight. Its response must no longer authorize a write.
  const beginCheck = useProfileCheck(
    editable && !localIssue && !outdated && !refused && !profileUnsupported(preview.error),
  );
  const save = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (input: SubmittedOrder) => saveOrder(client, parents, input),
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
  const submitted = save.variables;
  const layers = submitted?.routeInput?.message_profile;
  const rejected =
    submitted &&
    serverIssue(
      save.error,
      { document: submitted.document, ...layers },
      base.route?.message_profile?.route_override,
    );
  const issue = localIssue ?? rejected ?? serverIssue(preview.error, request);
  const effective =
    preview.result ??
    structure(previewRoute ? active : { document: active.document }, previewRoute, sample.channel);
  // A Route picked for preview cannot take ownership of a rejected profile field.
  const issueDraft = issue === rejected ? draft : active;
  const issueRoute = issue === rejected ? undefined : view;
  const involved = issue && structure(issueDraft, issueRoute, issue.channel);
  const invalidBlock =
    issue &&
    (involved?.blocks.find((item) => item.id === issue.id) ??
      effective.blocks.find((item) => item.id === issue.id));
  // A missing sort key follows its order selector. A cleared key belongs
  // to the layer that wrote the empty string, even when its rows are hidden.
  const sortKey = issue?.field === "order_label" || issue?.field === "resolved_order_label";
  // A server pointer names the submitted Thread layer. Only a local check
  // or a proven inherited conflict needs to look up the effective owner.
  const directThread = issue?.thread && !localIssue && issue.code !== "compact_inherited";
  const threadOrigin = directThread
    ? issue.source
    : issue?.thread && !sortKey
      ? threadStyle(issueDraft, invalidBlock, issueRoute, issue.channel).sources[issue.field]
      : undefined;
  const reviewThread =
    issue?.thread &&
    (sortKey ? !issue.inheritedOrder : !!sample.event || !!threadOrigin || !invalidBlock);
  const channelIssue = issue?.source === "profile_channel" || issue?.source === "route_channel";
  // The Root and Thread may share a block ID and a setting name. Mark only
  // the control that owns an explicit Thread value, including its channel.
  const fieldIssue =
    (sortKey || (threadOrigin && threadOrigin === issue?.source)) &&
    (channelIssue !== channelOnly ||
      (channelIssue && issue.channel !== sample.channel) ||
      !!sample.event !== !!reviewThread)
      ? undefined
      : issue;
  // A selected Route block is still editable in Profile only, where it
  // has no preview values. A preview-only addition remains inspectable.
  const target = editLayer(draft, layer, sample.channel);
  const selected =
    target.blocks.some((b) => b.id === selection) ||
    effective.blocks.some((b) => b.id === selection)
      ? selection
      : (target.blocks[0]?.id ?? effective.blocks[0]?.id ?? "");
  const block = effective.blocks.find((b) => b.id === selected);
  const source = effective.sources.find((s) => s.id === selected);
  const persisted =
    !base.route && editLayer(editorDraft(base.profile), layer, sample.channel).owns(selected);
  const edited = target.blocks.find((item) => item.id === selected);
  const inspected = edited ?? block;
  const inspectedSource = (edited && target.sources.find((item) => item.id === selected)) ?? source;
  const update = (next: typeof draft) => {
    if (save.isPending || !editable || held || outdated || next === draft) return;
    save.reset();
    const empty =
      !base.route?.message_profile?.route_channels &&
      next.channels &&
      !Object.keys(next.channels).length;
    setDraft(empty ? { ...next, channels: undefined } : next);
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
  const selectSample = (value: Sample) => {
    if (value.event && !sample.event) setPanel("properties");
    if (!value.event && sample.event) setPanel("structure");
    setSample(value.destinationId ? value : { ...value, destinationEtag: undefined });
  };
  const reviewIssue = () => {
    if (!issue) return;
    const origin = involved?.sources.find((item) => item.id === issue.id);
    const owner = sortKey
      ? issue.source
      : threadOrigin || origin?.settings[issue.field] || origin?.presence;
    const changeChannel =
      issue.channel && (owner === "profile_channel" || owner === "route_channel");
    setChannelOnly(!!changeChannel);
    setSample({
      ...sample,
      ...(changeChannel &&
        issue.channel && { channel: issue.channel, destinationId: "", destinationEtag: undefined }),
      event: reviewThread ? (sample.event ?? "alerts_added") : undefined,
      entry: undefined,
    });
    inspect(issue.id);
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
  const scope = route
    ? editable
      ? t("profileEditor.routeScope", { name: route.name })
      : t("profileEditor.routeReadOnly", { name: route.name })
    : editable
      ? t("profileEditor.profileScope", { name: profile.name })
      : t("profileEditor.profileReadOnly", { name: profile.name });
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
      {removing && (
        <MessageProfileImpact
          change={{ action: "delete_block", profile_id: base.profile.id, block_id: removing }}
          etag={base.profile.etag}
          activeKey={profileKey}
          disabled={disabled || !editable || dirty}
          close={() => setRemoving(undefined)}
          onApplied={restart}
        />
      )}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            {route ? (
              <h2 className="text-xl font-semibold wrap-anywhere">{profile.name}</h2>
            ) : (
              <PageTitle docs="page.message_profiles">{profile.name}</PageTitle>
            )}
            <ManagedByBadge tool={route ? route.managed_by : profile.managed_by} />
          </div>
          <p
            className="min-w-0 text-sm wrap-anywhere text-muted-foreground"
            data-testid="profile-scope"
          >
            {scope}
            {!editable && previewAllowed && <> {t("profileEditor.readOnlyPreview")}</>}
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
          {base.route && canEditProfile && editable && transferAllowed && (
            <MessageTemplateTransfer
              profile={base.profile}
              route={base.route}
              observed={{ route, profile, defaultId }}
              sample={sample}
              onDestinationChanged={clearDestination}
              destinationPicker={
                choices.targetMissing && (
                  <ProfileDestination
                    id="transfer-destination"
                    value={sample}
                    onChange={setSample}
                    choices={choices}
                  />
                )
              }
              disabled={disabled || dirty}
              onChanged={() => {
                if (routeKey) void client.invalidateQueries({ queryKey: routeKey }).then(restart);
                else restart();
              }}
            />
          )}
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
              onClick={() =>
                save.mutate({
                  signal: beginCheck(),
                  document: draft.document,
                  routeInput:
                    base.route && routeOrderInput(base.route, draft.local, draft.channels),
                })
              }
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
          {(invalidBlock || issue.thread) && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-auto max-w-full whitespace-normal"
              onClick={reviewIssue}
            >
              {t("blockOptions.review", {
                name:
                  reviewThread || !invalidBlock
                    ? t("blockOptions.thread")
                    : blockName(t, invalidBlock),
              })}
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
              setSample({
                ...sample,
                language: next?.policy.language ?? (i18n.language === "ru" ? "ru" : "en"),
                groupId: "",
                destinationId: "",
                destinationEtag: undefined,
                entry: undefined,
              });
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
                {t("messagePreview.effective", { name: r.name })}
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
      <MessageProfileOverrides
        route={!!route}
        sample={sample}
        setSample={selectSample}
        channelOnly={channelOnly}
        setChannelOnly={setChannelOnly}
        disabled={save.isPending}
      />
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
          {sample.event && (
            <p className="mb-3 text-sm text-muted-foreground">{t("profileLayers.rootHint")}</p>
          )}
          {!sample.event && editable && !disabled && (
            <MessageBlockActions
              kinds={target.kinds}
              onAdd={(added) => {
                update(target.add(added));
                inspect(added.id);
              }}
            />
          )}
          {!sample.event && layer !== "profile" && editable && hasOrder(target.current) && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="mb-2 max-w-full whitespace-normal"
              disabled={disabled}
              onClick={() => update(target.resetOrder())}
            >
              {t("profileEditor.resetOrder")}
            </Button>
          )}
          <MessageBlockTree
            blocks={target.blocks}
            selected={sample.event ? "" : selected}
            preview={effective.blocks}
            editable={!sample.event && editable && !disabled}
            onSelect={(id) => {
              if (sample.event) {
                setSample({ ...sample, event: undefined, entry: undefined });
                setPanel("properties");
              }
              setSelection(id);
            }}
            onMove={(id, offset) => {
              setSelection(id);
              update(target.move(id, offset));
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
          {sample.event ? (
            <MessageThreadStyle
              key={[layer, sample.channel].join("/")}
              editor={target}
              onChange={update}
              editable={editable}
              disabled={disabled}
              issue={fieldIssue}
              preview={preview.result}
              notice={draft.document.ack_timeout_notice}
              setNotice={
                editable && layer === "profile"
                  ? (notice) =>
                      update({
                        ...draft,
                        document: { ...draft.document, ack_timeout_notice: notice },
                      })
                  : undefined
              }
            />
          ) : (
            inspected &&
            inspectedSource && (
              <MessageBlockProperties
                key={[layer, sample.channel, selected].join("/")}
                block={inspected}
                source={inspectedSource}
                preview={block}
                previewSource={source}
                layer={layer}
                disabled={disabled}
                issue={fieldIssue?.id === selected ? fieldIssue : undefined}
                canReadRules={canReadRules}
                change={
                  editable && edited ? (patch) => update(target.change(selected, patch)) : undefined
                }
                referenced={!persisted && target.referenced(selected)}
                saveFirst={persisted && dirty}
                onRemove={
                  !target.owns(selected)
                    ? undefined
                    : () => {
                        if (persisted) {
                          if (!dirty) setRemoving(selected);
                          return;
                        }
                        const next = target.remove(selected);
                        if (next === draft) return;
                        update(next);
                        const index = target.blocks.findIndex((entry) => entry.id === selected);
                        const remaining = editLayer(next, layer, sample.channel).blocks;
                        const neighbor = remaining[index] ?? remaining.at(-1);
                        if (neighbor) inspect(neighbor.id);
                      }
                }
              />
            )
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
              {route ? (
                <PreviewMode
                  route={route}
                  effective={effectiveRoute}
                  onChange={setEffectiveRoute}
                />
              ) : (
                <p className="text-sm font-medium wrap-anywhere" data-testid="preview-context">
                  {view
                    ? t("messagePreview.effective", { name: view.name })
                    : t("profileEditor.noRoute")}
                </p>
              )}
              <MessageProfileSample
                value={sample}
                choices={choices}
                onChange={setSample}
                original={original}
              >
                <MessagePreviewControls model={preview} allowOriginal />
              </MessageProfileSample>
              <div
                id="profile-output"
                role="tabpanel"
                aria-labelledby={`profile-channel-tab-${formats[sample.channel]}`}
              >
                {outdated ? null : localIssue ? (
                  <p className="text-sm text-muted-foreground">{t("blockOptions.previewPaused")}</p>
                ) : !choices.available ? (
                  <p role="status">{t("profileEditor.unavailable")}</p>
                ) : !preview.available ? null : preview.error ? (
                  <ProfileIssues error={preview.error} />
                ) : preview.result ? (
                  <MessageProfilePreview
                    result={preview.result}
                    expanded={preview.expanded}
                    onExpand={preview.setExpanded}
                    selected={selected}
                    onSelect={setSelection}
                  />
                ) : (
                  <p role="status">{t("common.loading")}</p>
                )}
              </div>
              {canTest &&
                original &&
                effectiveRoute &&
                !sample.event &&
                choices.destination &&
                preview.result &&
                !disabled &&
                !issue && (
                  <MessageProfileTest
                    key={JSON.stringify(request)}
                    parents={parents}
                    draft={root}
                    target={choices.destination}
                    onDestinationChanged={clearDestination}
                    onStale={() => setConflict(true)}
                  />
                )}
              {canTest && (
                <MessageTestPanel
                  scope={base.route?.id ?? base.profile.id}
                  parents={parents}
                  draft={request}
                  reply={preview.result?.reply?.thread_event.kind}
                  current={
                    !!choices.destination &&
                    !choices.error &&
                    !disabled &&
                    !issue &&
                    !request.event &&
                    !request.timeline_entry_id &&
                    !request.republication &&
                    preview.available &&
                    !!preview.result
                  }
                  onDestinationChanged={clearDestination}
                  onRestore={(restored) =>
                    // The user may already have changed the channel, target
                    // or Timeline selection while the session read was pending.
                    setSample((previous) =>
                      previous === initialSample
                        ? {
                            ...previous,
                            channel: restored.channel,
                            destinationId: restored.destination_id,
                            destinationEtag: restored.destination_etag,
                          }
                        : previous,
                    )
                  }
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
