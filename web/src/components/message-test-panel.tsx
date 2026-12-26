// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useMutation } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  createMessageTestSession,
  previewMessageTestTarget,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import type { MessageProfileDraft, MessageTestSession, MessageTestTarget } from "../api/gen/model";
import { isApiError, useSession } from "../lib/api";
import {
  checkDestination,
  checkParents,
  DestinationChanged,
  type Parents,
  useProfileCheck,
} from "../lib/message-profile-requests";
import { profileUnsupported, useMessageTestAccess } from "../lib/message-profiles";
import { useTestOperations } from "../lib/message-test-operations";
import { type EditorTab, useEditorTab } from "../lib/message-test-session";
import { DocsLink } from "./docs-link";
import { ProfileIssues } from "./message-profile-preview";
import { MessageTestResults } from "./message-test-results";
import { TestAddress, TestTarget } from "./message-test-target";
import { Button } from "./ui/button";

interface PanelProps {
  scope: string;
  parents: Parents;
  draft: MessageProfileDraft;
  reply?: string;
  current: boolean;
  onRestore: (target: MessageTestTarget) => void;
  onDestinationChanged: () => void;
}

export function MessageTestPanel(props: PanelProps) {
  const { t } = useTranslation();
  const actor = useSession()?.user.id;
  const allowed = useMessageTestAccess(props.draft);
  const [unavailable, setUnavailable] = useState(false);
  if (!allowed || !actor) return null;
  if (unavailable) return <p role="status">{t("messageTests.unavailable")}</p>;
  return (
    <TabPanel
      key={actor + "/" + props.scope}
      {...props}
      actor={actor}
      onUnsupported={() => setUnavailable(true)}
    />
  );
}

type ActiveProps = PanelProps & { onUnsupported: () => void };

function TabPanel(props: ActiveProps & { actor: string }) {
  const { tab, startNew } = useEditorTab(props.scope, props.actor);
  if (!tab) return null;
  return <EditorSession key={tab.editor} {...props} tab={tab} startNew={startNew} />;
}

interface Controls extends ActiveProps {
  tab: EditorTab;
  startNew: () => void;
}

function EditorSession(props: Controls) {
  const { t } = useTranslation();
  const title = t("messageTests.title");
  const { tab, current, draft } = props;
  const [id, setId] = useState(tab.session);
  if (!id && (!current || !draft.destination_id || !draft.destination_etag)) return null;
  return (
    <section
      aria-label={title}
      data-testid="editor-tests"
      className="grid min-w-0 gap-3 rounded-lg border bg-muted/20 p-3 text-sm wrap-anywhere"
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h3 className="font-semibold">{title}</h3>
        <DocsLink to="field.editor_test" kind="learn_more" about={t("docs.fields.editorTest")} />
      </div>
      {id ? (
        <SessionControls {...props} id={id} />
      ) : (
        <OpenSession key={JSON.stringify(draft)} {...props} onOpened={setId} />
      )}
    </section>
  );
}

function matches(target: MessageTestTarget, draft: MessageProfileDraft) {
  return (
    target.destination_id === draft.destination_id &&
    target.destination_etag === draft.destination_etag &&
    target.channel === draft.channel
  );
}

// Remount on any preview revision. A new preview cannot reuse a warning or
// complete a check that belonged to an earlier target.
function OpenSession({
  draft,
  tab,
  parents,
  onOpened,
  onUnsupported,
  onDestinationChanged,
}: Controls & { onOpened: (id: string) => void }) {
  const { t } = useTranslation();
  const [target, setTarget] = useState<MessageTestTarget>();
  const begin = useProfileCheck();
  const check = useMutation({
    retry: false,
    networkMode: "always",
    gcTime: 0,
    mutationFn: async ({ signal, accepted }: { signal: AbortSignal; accepted?: boolean }) => {
      const destination_id = draft.destination_id;
      if (!destination_id) throw new DestinationChanged();
      await checkParents(parents, signal);
      await checkDestination(draft, signal);
      signal.throwIfAborted();
      const selection = { editor_id: tab.editor, destination_id };
      if (target && accepted !== undefined) {
        const session = await createMessageTestSession(
          {
            ...selection,
            draft,
            confirmation: target.confirmation,
            ...(accepted && { acknowledge_ordinary: true }),
          },
          { signal },
        );
        signal.throwIfAborted();
        if (!matches(session.target, draft)) throw new DestinationChanged();
        return { id: session.id };
      }
      const verified = await previewMessageTestTarget(selection, { signal });
      signal.throwIfAborted();
      if (!matches(verified, draft)) throw new DestinationChanged();
      return { target: verified };
    },
  });
  function request(accepted?: boolean) {
    const signal = AbortSignal.any([begin(), tab.signal]);
    check.mutate(
      { signal, accepted },
      {
        onSuccess: (result) => {
          if (signal.aborted) return;
          if (result.id) onOpened(result.id);
          else setTarget(result.target);
        },
        onError: (error) => {
          setTarget(undefined);
          if (profileUnsupported(error)) onUnsupported();
          if (error instanceof DestinationChanged) onDestinationChanged();
        },
      },
    );
  }
  return (
    <>
      <p className="text-xs text-muted-foreground">{t("messageTests.hint")}</p>
      {target ? (
        <TestTarget target={target} busy={check.isPending} onOpen={request} />
      ) : (
        <Button
          type="button"
          variant="outline"
          disabled={check.isPending}
          onClick={() => request()}
        >
          {t("messageTests.check")}
        </Button>
      )}
      {check.isPending && <p role="status">{t("common.loading")}</p>}
      {check.isError && <TestProblem error={check.error} />}
    </>
  );
}

export function TestProblem({ error }: { error: unknown }) {
  const { t } = useTranslation();
  if (isApiError(error)) {
    if (error.status === 404) return <p role="alert">{t("messageTests.ended")}</p>;
    if (error.status === 409)
      return (
        <p role="alert">
          {error.code === "message_test_thread_unavailable"
            ? t("messageTests.threadUnavailable")
            : error.code === "message_test_root_required"
              ? t("messageTests.rootRequired")
              : error.code === "message_test_target_changed" ||
                  error.code === "message_test_target_unavailable"
                ? t("messageTests.targetChanged")
                : t("messageTests.changed")}
        </p>
      );
  }
  return <ProfileIssues error={error} />;
}

function useRemaining(session: MessageTestSession | undefined, checkedAt: number) {
  const [now, setNow] = useState(Date.now);
  const remaining = session?.remaining_seconds;
  const seconds = Math.max(0, (remaining ?? 0) - Math.max(0, Math.floor((now - checkedAt) / 1000)));
  useEffect(() => {
    if (remaining && seconds > 0) {
      const untilExpiry = checkedAt + remaining * 1000 - Date.now();
      const timer = setTimeout(() => setNow(Date.now()), Math.min(untilExpiry, 60_000));
      return () => clearTimeout(timer);
    }
    return undefined;
  }, [seconds, remaining, checkedAt]);
  return seconds;
}

function SessionControls(props: Controls & { id: string }) {
  const { t } = useTranslation();
  const { id, tab, startNew, onUnsupported, onRestore, draft, current } = props;
  const [prompt, setPrompt] = useState(tab.prompt);
  const restore = useRef(!!tab.session);
  const { read, busy, error, ...actions } = useTestOperations(props);
  const session = read.isSuccess && !read.isFetching ? read.data : undefined;
  const seconds = useRemaining(session, read.dataUpdatedAt);
  useEffect(() => {
    if (profileUnsupported(read.error)) onUnsupported();
    if (!session || !seconds || prompt || tab.signal.aborted) return;
    tab.remember(id);
    if (restore.current) {
      restore.current = false;
      onRestore(session.target);
    }
  }, [read.error, onUnsupported, session, seconds, prompt, tab, id, onRestore]);

  if (profileUnsupported(read.error)) return <p role="status">{t("messageTests.unavailable")}</p>;
  if (read.isPending || read.isFetching || busy) return <p role="status">{t("common.loading")}</p>;
  const restart = (
    <Button type="button" variant="outline" onClick={startNew}>
      {t("messageTests.startNew")}
    </Button>
  );
  const refresh = (
    <Button type="button" variant="outline" onClick={() => void read.refetch()}>
      {t("messageTests.refresh")}
    </Button>
  );
  if (!session || !seconds)
    return (
      <>
        {read.isError ? (
          <TestProblem error={read.error} />
        ) : (
          <p role="alert">{t("messageTests.ended")}</p>
        )}
        {read.isError && refresh}
        {restart}
      </>
    );

  return (
    <>
      <TestAddress target={session.target} />
      <p role="status" className="text-xs text-muted-foreground" data-testid="editor-test-count">
        {t("messageTests.count", { count: session.known_message_count })} ·{" "}
        {t("messageTests.remaining", { count: Math.ceil(seconds / 60) })}
      </p>
      {prompt ? (
        <>
          <p>{t("messageTests.restore")}</p>
          <Button
            type="button"
            onClick={() => {
              void read.refetch().then((fresh) => {
                if (fresh.isSuccess && !tab.signal.aborted) setPrompt(false);
              });
            }}
          >
            {t("messageTests.continue")}
          </Button>
        </>
      ) : (
        <>
          {(!current || !matches(session.target, draft)) && (
            <p role="status">{t("messageTests.selectTarget")}</p>
          )}
          {error && <TestProblem error={error} />}
          <MessageTestResults
            {...actions}
            session={session}
            editor={tab.editor}
            draft={draft}
            reply={props.reply}
            current={current && matches(session.target, draft)}
          />
          {refresh}
        </>
      )}
      {restart}
    </>
  );
}
