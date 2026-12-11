import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute, stripSearchParams } from "@tanstack/react-router";
import { ArrowRight, Check, Info, Route as RouteIcon } from "lucide-react";
import { useId, useMemo, useState, type CSSProperties } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { problemKind } from "@/components/problems";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { BrandIcon, Empty, Pill, Tip } from "@/components/ui";
import { ACTIVE_MS, nextInLine, unrecovered } from "@/lib/activity";
import { api } from "@/lib/api";
import { ago, compact, maskLabel, parseTime, percent } from "@/lib/format";
import { activityQuery, credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { LiveConversation, Problem } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const SHOWN = ["all", "failures", "moves"] as const;
type Shown = (typeof SHOWN)[number];
const DEFAULTS = { show: "all" as Shown };

export const Route = createFileRoute("/activity")({
  validateSearch: (search: Record<string, unknown>): { show: Shown } => ({
    show: SHOWN.find((value) => value === search["show"]) ?? DEFAULTS.show,
  }),
  search: { middlewares: [stripSearchParams(DEFAULTS)] },
  component: ActivityPage,
});

/** How many problems are listed before the rest are asked for. */
const FIRST_PROBLEMS = 30;

const TILE = {
  warning: "bg-warning/15 text-warning",
  critical: "bg-critical/15 text-critical",
  neutral: "bg-fill text-ink-muted",
};

function ActivityPage() {
  const { showEmails } = useSession();
  const now = useNow();
  const id = useId();
  const client = useQueryClient();
  const navigate = Route.useNavigate();
  const { show } = Route.useSearch();
  const activity = useQuery(activityQuery);
  const quota = useQuery(quotaQuery);
  const credentials = useQuery(credentialsQuery);
  const [moving, setMoving] = useState<LiveConversation | null>(null);
  const [all, setAll] = useState(false);
  const release = useMutation({
    mutationFn: (sessionId: string) => api.releaseConversation(sessionId),
    onSuccess: () => setMoving(null),
    onSettled: () => client.invalidateQueries({ queryKey: activityQuery.queryKey }),
  });

  const labels = useMemo(() => {
    const map = new Map<string, string>();
    for (const file of credentials.data?.files ?? [])
      map.set(file.auth_index, file.email || file.account || file.label || file.name);
    for (const account of quota.data?.accounts ?? []) map.set(account.auth_index, account.label);
    return map;
  }, [credentials.data, quota.data]);
  const name = (authIndex: string) =>
    authIndex ? maskLabel(labels.get(authIndex) ?? authIndex.slice(0, 8), showEmails) : "Unknown";

  const conversations = activity.data?.conversations ?? [];
  const problems = activity.data?.problems ?? [];
  const active = conversations.filter(
    (conversation) => now - (parseTime(conversation.last_at) ?? 0) <= ACTIVE_MS,
  ).length;
  const failures = problems.filter((problem) => problem.kind !== "moved");
  const listed =
    show === "all"
      ? problems
      : show === "moves"
        ? problems.filter((p) => p.kind === "moved")
        : failures;
  const open = failures.reduce((sum, problem) => sum + unrecovered(problem), 0);

  return (
    <Shell title="Activity">
      <div className="page-content">
        <PageHeader
          title="Activity"
          sub={
            activity.data
              ? `${active} active · ${conversations.length} in the last hour · ${open} failed today`
              : "What is running and what went wrong"
          }
        />

        {activity.isError && !activity.data && (
          <Empty title="The hub could not be reached">{activity.error.message}</Empty>
        )}

        {activity.data && (
          <>
            <section
              className="card enter mb-4 p-6!"
              style={{ "--i": 2 } as CSSProperties}
              aria-labelledby={`${id}-live`}
            >
              <h2
                id={`${id}-live`}
                className="mb-3 flex items-baseline gap-2.5 text-[15px] font-semibold text-ink"
              >
                Conversations
                <span className="text-[13px] font-normal text-ink-subtle">last hour</span>
              </h2>
              {conversations.length === 0 ? (
                <p className="py-6 text-center text-[13px] text-ink-subtle">
                  Nothing has run in the last hour.
                </p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full min-w-[760px] border-collapse text-[13px]">
                    <thead>
                      <tr className="border-b border-line text-left text-xs text-ink-subtle">
                        <th scope="col" className="py-2 pr-4 font-normal">
                          Model
                        </th>
                        <th scope="col" className="py-2 pr-4 font-normal">
                          Account
                        </th>
                        <th scope="col" className="w-24 py-2 pr-4 font-normal">
                          Last
                        </th>
                        <th scope="col" className="w-24 py-2 pr-4 text-right font-normal">
                          Requests
                        </th>
                        <th scope="col" className="w-24 py-2 pr-4 text-right font-normal">
                          Tokens in
                        </th>
                        <th scope="col" className="w-24 py-2 pr-4 text-right font-normal">
                          From cache
                        </th>
                        <th scope="col" className="w-12 py-2">
                          <span className="sr-only">Move</span>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {conversations.map((conversation) => (
                        <ConversationRow
                          key={conversation.session_id}
                          conversation={conversation}
                          now={now}
                          name={name}
                          onMove={() => {
                            release.reset();
                            setMoving(conversation);
                          }}
                        />
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>

            <section
              className="card enter mb-4 p-6!"
              style={{ "--i": 3 } as CSSProperties}
              aria-labelledby={`${id}-problems`}
            >
              <div className="mb-2 flex flex-wrap items-center justify-between gap-3">
                <h2
                  id={`${id}-problems`}
                  className="flex items-baseline gap-2.5 text-[15px] font-semibold text-ink"
                >
                  Problems
                  <span className="text-[13px] font-normal text-ink-subtle">last 24h</span>
                </h2>
                <Segmented
                  label="Which problems to list"
                  value={show}
                  onChange={(value) => void navigate({ search: { show: value }, replace: true })}
                  options={[
                    { id: "all", label: "All" },
                    { id: "failures", label: "Failures" },
                    { id: "moves", label: "Moves" },
                  ]}
                />
              </div>
              {listed.length === 0 ? (
                <p className="flex items-center justify-center gap-2 py-6 text-[13px] text-ink-subtle">
                  <Check aria-hidden size={15} className="text-good" />
                  {show === "moves" ? "No conversation changed account." : "Nothing went wrong."}
                </p>
              ) : (
                <ul className="divide-y divide-line">
                  {(all ? listed : listed.slice(0, FIRST_PROBLEMS)).map((problem) => (
                    <ProblemRow
                      key={`${problem.at}-${problem.kind}-${problem.auth_index}-${problem.session_id ?? ""}-${problem.model ?? ""}-${problem.status ?? 0}`}
                      problem={problem}
                      now={now}
                      name={name}
                    />
                  ))}
                </ul>
              )}
              {!all && listed.length > FIRST_PROBLEMS && (
                <button type="button" className="link-more mt-3" onClick={() => setAll(true)}>
                  Show all {listed.length}
                </button>
              )}
            </section>
          </>
        )}

        <StatusBar />
      </div>

      {moving && (
        <MoveDialog
          conversation={moving}
          next={nextInLine(quota.data, moving.provider, moving.model)?.auth_index}
          name={name}
          busy={release.isPending}
          error={release.error?.message}
          onClose={() => setMoving(null)}
          onMove={() => release.mutate(moving.session_id)}
        />
      )}
    </Shell>
  );
}

function ConversationRow({
  conversation,
  now,
  name,
  onMove,
}: {
  conversation: LiveConversation;
  now: number;
  name: (authIndex: string) => string;
  onMove: () => void;
}) {
  const last = parseTime(conversation.last_at);
  const isActive = last !== null && now - last <= ACTIVE_MS;
  const elsewhere =
    conversation.bound &&
    conversation.bound_auth_index &&
    conversation.bound_auth_index !== conversation.auth_index;
  return (
    <tr className="border-b border-line last:border-b-0">
      <td className="py-3 pr-4">
        <span className="flex items-center gap-2.5">
          <BrandIcon provider={conversation.provider} size={16} />
          <span className="min-w-0">
            <span className="truncate font-medium text-ink">{conversation.model || "Unknown"}</span>
            <span className="ml-2 font-mono text-[11px] text-ink-subtle">
              {conversation.session_id.slice(0, 8)}
            </span>
          </span>
        </span>
      </td>
      <td className="py-3 pr-4">
        <span className="flex items-center gap-2 text-ink">
          {name(conversation.auth_index)}
          {elsewhere && (
            <Tip text="Its next request goes to this account.">
              <span className="inline-flex items-center gap-1 text-ink-muted">
                <ArrowRight aria-hidden size={13} />
                {name(conversation.bound_auth_index ?? "")}
              </span>
            </Tip>
          )}
          {!conversation.bound && (
            <Pill
              tone="neutral"
              tip="Not held to an account: its next request goes to whichever is next in line."
            >
              Free
            </Pill>
          )}
          {conversation.moves > 0 && (
            <Pill
              tone="neutral"
              tip="Times it has changed account. Each one sends the prompt again uncached."
            >
              {conversation.moves}× moved
            </Pill>
          )}
        </span>
      </td>
      <td className="py-3 pr-4">
        <span className="flex items-center gap-2 tabular-nums text-ink-muted">
          <span
            aria-hidden
            className={`size-1.5 rounded-full ${isActive ? "bg-good" : "bg-line-strong"}`}
          />
          {last === null ? "–" : ago(last, now)}
          <span className="sr-only">{isActive ? "active" : "idle"}</span>
        </span>
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink">
        {conversation.total.requests.toLocaleString()}
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink-muted">
        {compact(conversation.total.input_tokens)}
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink-muted">
        {percent(conversation.total.hit_rate * 100, 0)}
      </td>
      <td className="py-3 text-right">
        <Tip text="Move: route its next request afresh." tabStop={false}>
          <button
            type="button"
            className="icon-btn press"
            aria-label={`Move the ${conversation.model} conversation`}
            onClick={onMove}
          >
            <RouteIcon aria-hidden size={15} />
          </button>
        </Tip>
      </td>
    </tr>
  );
}

function ProblemRow({
  problem,
  now,
  name,
}: {
  problem: Problem;
  now: number;
  name: (authIndex: string) => string;
}) {
  const kind = problemKind(problem.kind);
  const cause = problem.cause ? problemKind(problem.cause) : null;
  const last = parseTime(problem.last_at);
  const moved = problem.kind === "moved";
  const back = Math.min(problem.recovered, problem.count);
  return (
    <li className="flex items-center gap-3 py-3">
      <Tip text={kind.what}>
        <span
          className={`flex size-9 shrink-0 items-center justify-center rounded-lg ${TILE[kind.tone]}`}
        >
          <kind.Icon aria-hidden size={16} />
        </span>
      </Tip>
      <div className="min-w-0 flex-1">
        <p className="flex items-center gap-2 text-[13px] font-medium text-ink">
          {kind.label}
          {problem.count > 1 && (
            <span className="font-normal tabular-nums text-ink-subtle">×{problem.count}</span>
          )}
          {problem.message && (
            <Tip text={problem.message}>
              <Info aria-label="What the provider said" size={13} className="text-ink-subtle" />
            </Tip>
          )}
        </p>
        <p className="mt-0.5 flex min-w-0 items-center gap-1.5 truncate text-xs text-ink-subtle">
          <BrandIcon provider={problem.provider} size={12} />
          {moved && problem.from_auth_index && (
            <>
              {name(problem.from_auth_index)}
              <ArrowRight aria-hidden size={12} />
            </>
          )}
          {name(problem.auth_index)}
          {problem.model && ` · ${problem.model}`}
          {!moved && problem.status ? ` · ${problem.status}` : ""}
        </p>
      </div>
      {moved && cause && (
        <Pill tone="warning" tip={`It left after this on the account it was on. ${cause.what}`}>
          {cause.label}
        </Pill>
      )}
      {!moved && back > 0 && (
        <Pill
          tone={back === problem.count ? "good" : "neutral"}
          icon={<Check aria-hidden size={11} />}
          tip={
            back === problem.count
              ? "Every one of these was retried and went through."
              : `${back} of ${problem.count} were retried and went through.`
          }
        >
          {back === problem.count ? "Recovered" : `${back}/${problem.count}`}
        </Pill>
      )}
      <span className="w-10 shrink-0 text-right text-xs tabular-nums text-ink-subtle">
        {last === null ? "" : ago(last, now)}
      </span>
    </li>
  );
}

function MoveDialog({
  conversation,
  next,
  name,
  busy,
  error,
  onClose,
  onMove,
}: {
  conversation: LiveConversation;
  /** The account it would go to, when the hub's order says. */
  next: string | undefined;
  name: (authIndex: string) => string;
  busy: boolean;
  error: string | undefined;
  onClose: () => void;
  onMove: () => void;
}) {
  const current = conversation.bound_auth_index || conversation.auth_index;
  const stays = next !== undefined && next === current;
  const prompt =
    conversation.total.requests > 0
      ? conversation.total.input_tokens / conversation.total.requests
      : 0;
  const cost = prompt > 0 ? `, about ${compact(prompt)} tokens` : "";
  return (
    <Modal
      open
      onClose={onClose}
      title={stays ? "Already on the next account" : "Move this conversation?"}
      description={
        stays
          ? `${name(current)} is first in line for ${conversation.model}, so it would stay there.`
          : next
            ? `Its next request goes to ${name(next)} and sends its prompt again uncached${cost}.`
            : `Its next request is routed afresh and sends its prompt again uncached${cost}.`
      }
    >
      {error && (
        <p role="alert" className="mb-3 text-[13px] text-critical">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className="btn press" onClick={onClose}>
          {stays ? "Close" : "Keep"}
        </button>
        {!stays && (
          <button type="button" className="btn btn-primary press" disabled={busy} onClick={onMove}>
            {busy ? "Moving…" : "Move"}
          </button>
        )}
      </div>
    </Modal>
  );
}
