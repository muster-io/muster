// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

import {
  getGetDestinationQueryKey,
  getListDestinationsQueryKey,
  testDestination,
} from "../api/gen/endpoints/destinations/destinations";
import type { MessageProfileDraft } from "../api/gen/model";
import { isStale } from "../lib/api";
import { checkParents, type Parents, refreshParents } from "../lib/message-profile-requests";
import { profileUnsupported } from "../lib/message-profiles";
import { TestResult } from "./destination-test-panel";
import { sentText } from "./message-layout-test-message";
import { ProfileIssues } from "./message-profile-preview";
import { Button } from "./ui/button";

// One mounted instance belongs to a single preview revision and target.
// Changing the sample cannot attach a late test result to a different draft.
export function MessageProfileTest({
  parents,
  draft,
  target,
  onStale,
}: {
  parents: Parents;
  draft: MessageProfileDraft;
  target: { id: string; name: string };
  onStale: () => void;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const checking = useRef<AbortController | null>(null);
  useEffect(() => () => checking.current?.abort(), []);
  const send = useMutation({
    retry: false,
    mutationFn: async () => {
      const controller = new AbortController();
      checking.current = controller;
      await checkParents(parents, controller.signal);
      controller.signal.throwIfAborted();
      return testDestination(target.id, { profile_draft: draft });
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: getGetDestinationQueryKey(target.id) });
      void client.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
    },
  });
  const sent = send.isSuccess ? sentText(t, send.data, target.name) : null;
  return (
    <section className="grid min-w-0 gap-2 border-t pt-3">
      <p className="text-xs text-muted-foreground">
        {t("profileEditor.testHint", { name: target.name })}
      </p>
      <Button
        type="button"
        variant="outline"
        data-testid="profile-test"
        disabled={send.isPending || profileUnsupported(send.error) || isStale(send.error)}
        onClick={() =>
          send.mutate(undefined, {
            onError: (error) => {
              if (isStale(error)) {
                refreshParents(client, parents);
                onStale();
              }
            },
          })
        }
      >
        {t("destinationTest.send")}
      </Button>
      {send.isError && <ProfileIssues error={send.error} />}
      {sent && (
        <p role="status" className="text-sm wrap-anywhere">
          {sent}
        </p>
      )}
      {send.isSuccess && <TestResult result={send.data} />}
    </section>
  );
}
