// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import {
  getGetDestinationQueryKey,
  getListDestinationsQueryKey,
  testDestination,
} from "../api/gen/endpoints/destinations/destinations";
import type { MessageProfileDraft } from "../api/gen/model";
import { isStale } from "../lib/api";
import {
  checkDestination,
  checkParents,
  DestinationChanged,
  draftResponse,
  type Parents,
  refreshParents,
  useProfileCheck,
} from "../lib/message-profile-requests";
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
  onDestinationChanged,
  onStale,
}: {
  parents: Parents;
  draft: MessageProfileDraft;
  target: { id: string; name: string };
  onDestinationChanged: () => void;
  onStale: () => void;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const beginCheck = useProfileCheck();
  const send = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: async (signal: AbortSignal) => {
      await checkParents(parents, signal);
      await checkDestination(draft, signal);
      signal.throwIfAborted();
      const response = testDestination(target.id, { profile_draft: draft });
      return { name: target.name, result: await draftResponse(draft, signal, response) };
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: getGetDestinationQueryKey(target.id) });
      void client.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
    },
  });
  const sent = send.isSuccess ? sentText(t, send.data.result, send.data.name) : null;
  if (
    draft.source !== undefined ||
    draft.simulation !== undefined ||
    draft.event !== undefined ||
    draft.timeline_entry_id !== undefined ||
    draft.republication !== undefined
  )
    return null;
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
          send.mutate(beginCheck(), {
            onError: (error) => {
              if (error instanceof DestinationChanged) {
                onDestinationChanged();
              } else if (isStale(error)) {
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
      {send.isSuccess && <TestResult result={send.data.result} />}
    </section>
  );
}
