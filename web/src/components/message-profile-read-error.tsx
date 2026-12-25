// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import { isApiError } from "../lib/api";
import { profileProblem } from "../lib/message-profiles";
import { Button } from "./ui/button";

interface Read {
  error: unknown;
  isFetching: boolean;
  refetch: () => Promise<unknown>;
}

export function MessageProfileReadError({ read }: { read: Read }) {
  const { t } = useTranslation();
  const denied = isApiError(read.error) && (read.error.status === 401 || read.error.status === 403);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <p role="alert" className="text-sm text-destructive">
        {profileProblem(t, read.error)}
      </p>
      {!denied && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={read.isFetching}
          onClick={() => void read.refetch()}
        >
          {t("common.reload")}
        </Button>
      )}
    </div>
  );
}
