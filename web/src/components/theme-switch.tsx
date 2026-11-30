// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The theme switch (C-39 UI) of the profile's section "Theme" and of the user menu: three buttons, System, Light and
// Dark, the chosen one pressed, and the line under them that says what the page shows. A choice applies at once and is
// saved with updateMe; the profile is read again first, so that the name sent is the newest and the time zone and the
// language, left out, stay as they are, whatever another tab changed meanwhile (C-39.FR-2).

import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import { getGetMeQueryKey, getMe, updateMe, useGetMe } from "../api/gen/endpoints/profile/profile";
import type { Me, Theme } from "../api/gen/model";
import { SESSION_QUERY_KEY, type SessionRead, problemText } from "../lib/api";
import { applyTheme, readCopy, useSystemDark, writeCopy } from "../lib/theme";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

const CHOICES: readonly Theme[] = ["system", "light", "dark"];

function choiceLabel(t: TFunction, theme: Theme): string {
  switch (theme) {
    case "light":
      return t("theme.light");
    case "dark":
      return t("theme.dark");
    default:
      return t("theme.system");
  }
}

/** The line under the buttons: what System shows now, or the fixed theme. */
export function themeStatus(t: TFunction, theme: Theme, systemDark: boolean): string {
  switch (theme) {
    case "light":
      return t("theme.status.light");
    case "dark":
      return t("theme.status.dark");
    default:
      return systemDark ? t("theme.status.systemDark") : t("theme.status.systemLight");
  }
}

/** Saves a theme: applies it at once, reads the profile, and sends its newest name with the theme. */
function useSaveTheme() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (theme: Theme) => {
      const fresh = await getMe();
      return updateMe({ name: fresh.user.name, theme });
    },
    onMutate: (theme) => {
      applyTheme(theme);
    },
    onSuccess: (me) => {
      applyTheme(me.theme);
      writeCopy(me.theme);
      queryClient.setQueryData(getGetMeQueryKey(), me);
      queryClient.setQueryData<SessionRead>(SESSION_QUERY_KEY, (old) =>
        old?.session ? { ...old, session: { ...old.session, user: me.user } } : old,
      );
    },
    onError: () => {
      applyTheme(queryClient.getQueryData<Me>(getGetMeQueryKey())?.theme ?? readCopy());
    },
  });
}

/**
 * The switch. Its buttons form a group named "Theme" of their own unless a labelled group holds them already, as the
 * user menu's does (labelled false). While a choice is being saved the buttons take no other, and keep the focus.
 */
export function ThemeSwitch({
  className,
  labelled = true,
}: {
  className?: string;
  labelled?: boolean;
}) {
  const { t } = useTranslation();
  const me = useGetMe();
  const save = useSaveTheme();
  const systemDark = useSystemDark();
  const chosen = save.isPending ? save.variables : me.data?.theme;
  return (
    <div className={cn("flex flex-col gap-2", className)} data-testid="theme-switch">
      <div
        role={labelled ? "group" : undefined}
        aria-label={labelled ? t("theme.title") : undefined}
        className="flex flex-nowrap gap-1"
      >
        {CHOICES.map((theme) => (
          <Button
            key={theme}
            type="button"
            size="sm"
            variant={chosen === theme ? "default" : "outline"}
            aria-pressed={chosen === theme}
            disabled={chosen === undefined || save.isPending}
            focusableWhenDisabled
            onClick={() => {
              if (theme !== chosen) {
                save.mutate(theme);
              }
            }}
          >
            {choiceLabel(t, theme)}
          </Button>
        ))}
      </div>
      <p role="status" data-testid="theme-status" className="text-sm text-muted-foreground">
        {chosen === undefined ? "" : themeStatus(t, chosen, systemDark)}
      </p>
      {save.isError && (
        <p role="alert" className="text-sm text-destructive">
          {problemText(t, save.error)}
        </p>
      )}
    </div>
  );
}
