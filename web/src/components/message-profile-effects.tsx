// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { hashKey } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import type {
  ImpactRouteState,
  MessageProfileSummary,
  ProfileChange,
  ProfileChannels,
  ProfileImpact,
  Route,
  Team,
} from "../api/gen/model";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

type Named = { id: string; name: string };
export function identify(items: readonly Named[], id: string) {
  const name = items.find((item) => item.id === id)?.name;
  return name ? name + " (" + id + ")" : id;
}

export function ProfileChoice({
  label,
  items,
  owner,
  value,
  inherit,
  onSelect,
}: {
  label: string;
  items: MessageProfileSummary[];
  owner: string | null;
  value?: string | null;
  inherit?: boolean;
  onSelect: (value: string) => void;
}) {
  const { t } = useTranslation();
  const available = items.filter((p) => p.owning_team_id === null || p.owning_team_id === owner);
  return (
    <label className="grid min-w-0 gap-1 font-medium">
      {label}
      <NativeSelect
        className="w-full min-w-0"
        aria-label={label}
        value={value === null ? "inherit" : (value ?? "")}
        onChange={(e) => onSelect(e.target.value)}
      >
        <NativeSelectOption disabled value="">
          {t("profileImpact.select")}
        </NativeSelectOption>
        {inherit && (
          <NativeSelectOption value="inherit">{t("profileImpact.inherit")}</NativeSelectOption>
        )}
        {value && !available.some((item) => item.id === value) && (
          <NativeSelectOption disabled value={value}>
            {t("profileImpact.missing")} ({value})
          </NativeSelectOption>
        )}
        {available.map((item) => (
          <NativeSelectOption key={item.id} value={item.id}>
            {item.name}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </label>
  );
}

function Differences({ state }: { state: ImpactRouteState }) {
  const { t } = useTranslation();
  const layers: string[] = [];
  if (state.message_layout || state.message_labels || state.legacy || state.legacy_positions)
    layers.push(t("profileImpact.legacy"));
  const sections = (name: string, layer: ImpactRouteState["route_override"]) => {
    if (!layer) return;
    const parts = [];
    if (layer.blocks?.length || layer.changes?.length) parts.push(t("profileImpact.blocks"));
    if (layer.order) parts.push(t("profileImpact.order"));
    if (layer.thread || layer.reset_thread) parts.push(t("profileImpact.thread"));
    if (parts.length) layers.push(name + " · " + parts.join(", "));
  };
  sections(t("profileImpact.common"), state.route_override);
  for (const [channel, layer] of Object.entries(state.route_channels ?? {}))
    sections(channel, layer);
  return <p className="text-muted-foreground">{layers.join(" · ") || t("profileImpact.none")}</p>;
}

function Details({ before, after }: { before: unknown; after: unknown }) {
  const { t } = useTranslation();
  return (
    <details className="min-w-0">
      <summary className="cursor-pointer text-primary">{t("profileImpact.details")}</summary>
      <div className="mt-2 grid min-w-0 gap-2 sm:grid-cols-2">
        {[before, after].map((state, index) =>
          state ? (
            <div key={index === 0 ? "before" : "after"} className="min-w-0">
              <h5 className="font-medium">
                {index === 0 ? t("profileImpact.before") : t("profileImpact.after")}
              </h5>
              <pre className="max-h-64 overflow-auto rounded-md bg-muted p-2 text-xs whitespace-pre-wrap wrap-anywhere">
                {JSON.stringify(state, null, 2)}
              </pre>
            </div>
          ) : null,
        )}
      </div>
    </details>
  );
}

function RemovedReferences({
  before,
  after,
}: {
  before?: ProfileChannels;
  after?: ProfileChannels;
}) {
  const { t } = useTranslation();
  const channels = Object.keys(before ?? {}).filter(
    (key) => hashKey([before?.[key]]) !== hashKey([after?.[key]]),
  );
  return channels.length ? (
    <p>{t("profileImpact.channels", { names: channels.join(", ") })}</p>
  ) : null;
}

function descriptions(t: TFunction) {
  return {
    unchanged: t("profileImpact.unchanged"),
    follow: t("profileImpact.follow"),
    owner: t("profileImpact.owner"),
    replace: t("profileImpact.replace"),
    remove_block: t("profileImpact.removeBlock"),
    needs_replacement: t("profileImpact.needs"),
    pin: t("profileImpact.pin"),
    reset: t("profileImpact.reset"),
  };
}

export function MessageProfileEffects({
  analysis,
  change,
  profiles,
  teams,
  routes,
  update,
}: {
  analysis: ProfileImpact;
  change: ProfileChange;
  profiles: MessageProfileSummary[];
  teams: Team[];
  routes: Route[];
  update: (next: ProfileChange) => void;
}) {
  const { t } = useTranslation();
  const profile = (id: string) => identify(profiles, id);
  const team = (id: string | null) => (id ? identify(teams, id) : t("nav.organization"));
  const subject =
    change.action === "transfer_profile" || change.action === "delete_profile"
      ? change.profile_id
      : undefined;
  const choices = profiles.filter((p) => p.id !== subject);
  const effects = descriptions(t);
  const assignment = (state: ImpactRouteState) => (
    <div className="grid min-w-0 gap-1">
      <p>{state.owning_team_id ? team(state.owning_team_id) : t("teams.owner.none")}</p>
      <p>
        {state.profile_id
          ? t("profileImpact.explicit", { name: profile(state.profile_id) })
          : t("profileImpact.inherited", { name: profile(state.effective_profile_id) })}
      </p>
      <Differences state={state} />
    </div>
  );
  return (
    <div className="grid min-w-0 gap-3" data-testid="impact-analysis">
      <div className="grid min-w-0 gap-2 rounded-lg bg-muted/50 p-3">
        <p>
          {t("profileImpact.default")} · {profile(analysis.default_profile_id)}
          {analysis.new_default_profile_id &&
            analysis.new_default_profile_id !== analysis.default_profile_id && (
              <> → {profile(analysis.new_default_profile_id)}</>
            )}
        </p>
        {(analysis.default_required || (subject && change.default_profile_id)) && (
          <ProfileChoice
            label={t("profileImpact.replacementDefault")}
            owner={null}
            items={choices}
            value={change.default_profile_id}
            onSelect={(id) => update({ ...change, default_profile_id: id })}
          />
        )}
        <details>
          <summary className="cursor-pointer">{t("profileImpact.versions")}</summary>
          <ul className="grid gap-1 pt-1 text-xs">
            <li>
              {t("nav.organization")} ({analysis.organization_id}) · {analysis.organization_etag}
            </li>
            {analysis.profiles.map((p) => (
              <li key={p.id}>
                {profile(p.id)} · {p.etag}
              </li>
            ))}
            {analysis.teams.map((tm) => (
              <li key={tm.id}>
                {team(tm.id)} · {tm.etag}
              </li>
            ))}
          </ul>
        </details>
      </div>
      {analysis.profiles
        .filter((p) => p.id === analysis.target_id)
        .map((p) => (
          <div key={p.id} className="grid min-w-0 gap-2">
            <h3 className="font-semibold">{profile(p.id)}</h3>
            <p>
              {team(p.owning_team_id)} →{" "}
              {p.deleted ? t("profileImpact.deleted") : team(p.new_owning_team_id)}
            </p>
            {change.block_id && (
              <p className="text-destructive">
                {t("profileImpact.block", { id: change.block_id })}
              </p>
            )}
            {p.before && (
              <RemovedReferences
                before={p.before.profile_channels}
                after={p.after?.profile_channels}
              />
            )}
            {p.before && <Details before={p.before} after={p.after} />}
          </div>
        ))}
      {analysis.routes.map((r) => {
        const name = identify(routes, r.id);
        const chosen = change.replacements?.find((replacement) => replacement.route_id === r.id);
        const owner =
          change.action === "change_route_owner"
            ? (change.owning_team_id ?? null)
            : r.before.owning_team_id;
        const reset = change.reset_route_ids ?? [];
        return (
          <section
            key={r.id}
            className="grid min-w-0 gap-2 rounded-lg border p-3"
            data-testid="impact-route"
          >
            <h3 className="font-semibold">
              {name} · {r.etag}
            </h3>
            <p className="font-medium">{effects[r.effect]}</p>
            {r.effect === "remove_block" && (
              <RemovedReferences before={r.before.route_channels} after={r.after?.route_channels} />
            )}
            <div className="grid min-w-0 gap-3 sm:grid-cols-2">
              <div>
                <h4 className="font-medium">{t("profileImpact.before")}</h4>
                {assignment(r.before)}
              </div>
              {r.after && (
                <div>
                  <h4 className="font-medium">{t("profileImpact.after")}</h4>
                  {assignment(r.after)}
                </div>
              )}
            </div>
            {!!r.lost_block_ids?.length && (
              <p className="text-destructive">
                {t("profileImpact.lost", { ids: r.lost_block_ids.join(", ") })}
              </p>
            )}
            {(r.effect === "needs_replacement" || chosen) && (
              <ProfileChoice
                label={t("profileImpact.substitute", { name })}
                items={choices}
                owner={owner}
                inherit
                value={chosen?.profile_id}
                onSelect={(value) =>
                  update({
                    ...change,
                    replacements: [
                      ...(change.replacements ?? []).filter((item) => item.route_id !== r.id),
                      { route_id: r.id, profile_id: value === "inherit" ? null : value },
                    ],
                  })
                }
              />
            )}
            {(r.effect === "pin" || r.effect === "reset") && (
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  className="mt-1 accent-primary"
                  checked={reset.includes(r.id)}
                  onChange={(event) =>
                    update({
                      ...change,
                      reset_route_ids: event.target.checked
                        ? [...reset, r.id]
                        : reset.filter((id) => id !== r.id),
                    })
                  }
                />
                {t("profileImpact.resetChoice", { name })}
              </label>
            )}
            <Details before={r.before} after={r.after} />
          </section>
        );
      })}
    </div>
  );
}
