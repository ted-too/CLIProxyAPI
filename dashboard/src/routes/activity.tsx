import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, createFileRoute, stripSearchParams } from "@tanstack/react-router";
import {
  ArrowLeftRight,
  ArrowRight,
  Check,
  ChevronRight,
  CornerDownRight,
  Ellipsis,
  Info,
  Moon,
  RefreshCcw,
  ShieldCheck,
  Snowflake,
} from "lucide-react";
import { Fragment, useEffect, useId, useMemo, useState, type CSSProperties } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { problemKind } from "@/components/problems";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { BrandIcon, ButtonLabel, Empty, Loading, Pill, Tip } from "@/components/ui";
import { ACTIVE_MS, addUp, groupConversations, splitShort, unrecovered } from "@/lib/activity";
import { api } from "@/lib/api";
import { ago, compact, lifetime, maskLabel, modelName, parseTime, percent } from "@/lib/format";
import { activityQuery, credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { CacheTally, LiveConversation, Problem } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const SHOWN = ["all", "failures", "moves"] as const;
type Shown = (typeof SHOWN)[number];
/** How far back conversations go, in hours: the last hour, or as long as the hub remembers them. */
const SINCE = [1, 24] as const;
type Since = (typeof SINCE)[number];
const DEFAULTS = { show: "all" as Shown, since: 1 as Since };

type Search = {
  show: Shown;
  since: Since;
  /** A conversation to bring into view, when arriving from a link to it. */
  focus?: string;
};

export const Route = createFileRoute("/activity")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    show: SHOWN.find((value) => value === search["show"]) ?? DEFAULTS.show,
    since: SINCE.find((value) => value === Number(search["since"])) ?? DEFAULTS.since,
    ...(typeof search["focus"] === "string" && search["focus"] ? { focus: search["focus"] } : {}),
  }),
  search: { middlewares: [stripSearchParams(DEFAULTS)] },
  component: ActivityPage,
});

/** How many conversations are listed before the rest are asked for. */
const FIRST_GROUPS = 12;

/** The key the short calls unfold under; no session id is empty. */
const SHORT = "";

/** How many problems are listed before the rest are asked for. */
const FIRST_PROBLEMS = 30;

const TILE = {
  warning: "bg-warning/15 text-warning",
  critical: "bg-critical/15 text-critical",
  info: "bg-(--series-1)/15 text-(--series-1)",
  neutral: "bg-fill text-ink-muted",
};

/** A session id short enough to tell conversations apart: the start of its last part, past any "claude:" prefix. */
function shortId(sessionId: string): string {
  return sessionId.slice(sessionId.lastIndexOf(":") + 1).slice(0, 8);
}

/** Why a conversation cannot be moved, when the hub says it cannot; empty when it can. */
function fixedWhy(conversation: LiveConversation, name: (authIndex: string) => string): string {
  if (!conversation.fixed) return "";
  if (conversation.fixed === "only_account") {
    const current = conversation.bound_auth_index || conversation.auth_index;
    return `Only ${name(current)} has ${modelName(conversation.model) || "this model"}`;
  }
  if (conversation.fixed === "no_room") return "No other account has room for it.";
  return "It has nowhere else to go.";
}

function ActivityPage() {
  const { showEmails } = useSession();
  const now = useNow();
  const id = useId();
  const client = useQueryClient();
  const navigate = Route.useNavigate();
  const { show, since, focus } = Route.useSearch();
  const activity = useQuery(activityQuery(since * 60));
  const quota = useQuery(quotaQuery);
  const credentials = useQuery(credentialsQuery);
  const [moving, setMoving] = useState<LiveConversation | null>(null);
  const [all, setAll] = useState(false);
  const [allGroups, setAllGroups] = useState(false);
  /** The conversations whose side conversations are shown. */
  const [unfolded, setUnfolded] = useState<ReadonlySet<string>>(new Set());
  const toggle = (key: string) =>
    setUnfolded((current) => {
      const next = new Set(current);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  const release = useMutation({
    mutationFn: (sessionId: string) => api.releaseConversation(sessionId),
    onSuccess: () => setMoving(null),
    onSettled: () => client.invalidateQueries({ queryKey: ["activity"] }),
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
  // Subagents and side calls are folded under the conversation they belong to.
  // One-off calls with no parent are gathered into one row at the bottom.
  const { groups, short } = splitShort(groupConversations(conversations));
  const shortSum = addUp(short);
  const active = groups.filter((group) => now - group.lastAt <= ACTIVE_MS).length;
  // A conversation arrived at by a link is brought into view, wherever it is folded.
  const focusInShort = short.some((call) => call.session_id === focus);
  const holdsFocus = (group: (typeof groups)[number]) =>
    focus !== undefined && group.side.some((side) => side.session_id === focus);
  const shownGroups = allGroups || focus ? groups : groups.slice(0, FIRST_GROUPS);
  const span = since === 1 ? "hour" : "day";
  useEffect(() => {
    if (focus && activity.data)
      document
        .querySelector(`#conversation-${CSS.escape(focus)}`)
        ?.scrollIntoView({ block: "center" });
  }, [focus, activity.data]);
  const failures = problems.filter((problem) => problem.kind !== "moved");
  const listed =
    show === "all"
      ? problems
      : show === "moves"
        ? problems.filter((problem) => problem.kind === "moved")
        : failures;
  const open = failures.reduce((sum, problem) => sum + unrecovered(problem), 0);
  const quiet = conversations.length === 0 && problems.length === 0;

  return (
    <Shell title="Activity">
      {/* While another span loads, the list keeps what it had, dimmed. */}
      <div
        className="page-content"
        style={activity.isPlaceholderData ? { opacity: 0.6 } : undefined}
      >
        <PageHeader
          title="Activity"
          sub={
            !activity.data
              ? "What is running and what went wrong"
              : quiet
                ? `Quiet for the last ${span}`
                : `${active} active · ${groups.length} in the last ${span}${short.length > 0 ? ` · ${short.length} short` : ""}${open > 0 ? ` · ${open} failed in 24h` : ""}`
          }
        />

        {activity.isPending && <Loading what="activity" />}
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
              <div className="flex min-h-[34px] flex-wrap items-center justify-between gap-3">
                <h2 id={`${id}-live`} className="text-[15px] font-semibold text-ink">
                  Conversations
                </h2>
                <Segmented
                  label="How far back"
                  value={String(since)}
                  onChange={(value) =>
                    void navigate({
                      search: (previous) => ({ ...previous, since: Number(value) as Since }),
                      replace: true,
                    })
                  }
                  options={[
                    { id: "1", label: "1h" },
                    { id: "24", label: "24h" },
                  ]}
                />
              </div>
              {conversations.length === 0 ? (
                <p className="mt-3 flex items-center gap-2.5 text-[13px] text-ink-muted">
                  <Moon aria-hidden size={15} className="text-ink-subtle" />
                  Nothing ran.
                </p>
              ) : (
                <table className="mt-3 w-full border-collapse text-[13px]">
                  <thead>
                    <tr className="border-b border-line text-left text-xs text-ink-subtle">
                      <th scope="col" className="py-2 pr-4 font-normal">
                        Conversation
                      </th>
                      <th scope="col" className="w-20 py-2 pr-4 font-normal">
                        Last
                      </th>
                      <th
                        scope="col"
                        className="w-24 py-2 pr-4 text-right font-normal max-md:hidden"
                      >
                        Requests
                      </th>
                      <th
                        scope="col"
                        className="w-24 py-2 pr-4 text-right font-normal max-md:hidden"
                      >
                        Tokens in
                      </th>
                      <th scope="col" className="w-24 py-2 pr-4 text-right font-normal">
                        From cache
                      </th>
                      <th scope="col" className="w-10 py-2">
                        <span className="sr-only">Move</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {shownGroups.map((group) => {
                      const isOpen = unfolded.has(group.main.session_id) || holdsFocus(group);
                      return (
                        <Fragment key={group.main.session_id}>
                          <ConversationRow
                            conversation={group.main}
                            total={group.total}
                            last={group.lastAt}
                            now={now}
                            name={name}
                            side={group.side.length}
                            highlighted={focus === group.main.session_id}
                            open={isOpen}
                            onToggle={() => toggle(group.main.session_id)}
                            fixed={fixedWhy(group.main, name)}
                            moveTip={
                              group.main.move_to
                                ? `Move to ${name(group.main.move_to)}`
                                : "Move to another account"
                            }
                            onMove={() => {
                              release.reset();
                              setMoving(group.main);
                            }}
                          />
                          {isOpen &&
                            group.side.map((side) => (
                              <ConversationRow
                                key={side.session_id}
                                conversation={side}
                                total={side.total}
                                last={parseTime(side.last_at)}
                                now={now}
                                name={name}
                                highlighted={focus === side.session_id}
                                child
                              />
                            ))}
                        </Fragment>
                      );
                    })}
                    {short.length > 0 && (
                      <>
                        <ShortRow
                          count={short.length}
                          total={shortSum.total}
                          last={shortSum.lastAt}
                          now={now}
                          open={unfolded.has(SHORT) || focusInShort}
                          onToggle={() => toggle(SHORT)}
                        />
                        {(unfolded.has(SHORT) || focusInShort) &&
                          short.map((call) => (
                            <ConversationRow
                              key={call.session_id}
                              conversation={call}
                              total={call.total}
                              last={parseTime(call.last_at)}
                              now={now}
                              name={name}
                              highlighted={focus === call.session_id}
                              child
                              brand
                            />
                          ))}
                      </>
                    )}
                  </tbody>
                </table>
              )}
              {shownGroups.length < groups.length && (
                <button type="button" className="link-more mt-3" onClick={() => setAllGroups(true)}>
                  Show all {groups.length}
                </button>
              )}
            </section>

            {/* Like the status bar, this is only there when there is something to show. */}
            {problems.length > 0 && (
              <section
                className="card enter mb-4 p-6!"
                style={{ "--i": 3 } as CSSProperties}
                aria-labelledby={`${id}-problems`}
              >
                <div className="flex min-h-[34px] flex-wrap items-center justify-between gap-3">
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
                    onChange={(value) =>
                      void navigate({
                        search: (previous) => ({ ...previous, show: value }),
                        replace: true,
                      })
                    }
                    options={[
                      { id: "all", label: "All" },
                      { id: "failures", label: "Failures" },
                      { id: "moves", label: "Moves" },
                    ]}
                  />
                </div>
                {listed.length === 0 ? (
                  <p className="mt-2 flex items-center gap-2.5 text-[13px] text-ink-muted">
                    <ShieldCheck aria-hidden size={15} className="text-good" />
                    {show === "moves" ? "No conversation changed account." : "No request failed."}
                  </p>
                ) : (
                  <ul className="mt-1 divide-y divide-line">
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
            )}
          </>
        )}

        <StatusBar />
      </div>

      {moving && (
        <MoveDialog
          conversation={moving}
          next={moving.move_to}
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

/** An account's name, as a way to its row on the Accounts page. */
function AccountLink({
  authIndex,
  name,
}: {
  authIndex: string;
  name: (authIndex: string) => string;
}) {
  if (!authIndex) return <span className="truncate">{name(authIndex)}</span>;
  return (
    <Link
      to="/accounts"
      search={{ focus: authIndex }}
      className="truncate text-inherit no-underline outline-none hover:text-ink hover:underline focus-visible:text-ink focus-visible:underline"
    >
      {name(authIndex)}
    </Link>
  );
}

function ConversationRow({
  conversation,
  total,
  last,
  now,
  name,
  side = 0,
  open = false,
  onToggle,
  child = false,
  brand = false,
  highlighted = false,
  fixed = "",
  moveTip = "Move to another account",
  onMove,
}: {
  conversation: LiveConversation;
  /** What the row counts: the conversation alone, or with its side conversations. */
  total: CacheTally;
  /** When the row last finished a request. */
  last: number | null;
  now: number;
  name: (authIndex: string) => string;
  /** How many side conversations are folded under it. */
  side?: number;
  open?: boolean;
  onToggle?: () => void;
  /** A side conversation, shown under its parent. */
  child?: boolean;
  /** Show the provider's mark on a child row: short calls are from several providers. */
  brand?: boolean;
  /** The conversation a link pointed at. */
  highlighted?: boolean;
  /** Why it cannot be moved; empty when it can. */
  fixed?: string;
  /** What the move button says it will do. */
  moveTip?: string;
  onMove?: () => void;
}) {
  const isActive = last !== null && now - last <= ACTIVE_MS;
  const ownLast = parseTime(conversation.last_at);
  const cold =
    !!conversation.cache_seconds &&
    ownLast !== null &&
    now - ownLast > conversation.cache_seconds * 1000;
  const elsewhere =
    conversation.bound &&
    conversation.bound_auth_index &&
    conversation.bound_auth_index !== conversation.auth_index;
  return (
    <tr
      id={`conversation-${conversation.session_id}`}
      className={`border-b border-line last:border-b-0 ${highlighted ? "bg-fill" : ""}`}
    >
      <td className={`pr-4 ${child ? "py-2 pl-[30px]" : "py-3"} ${highlighted ? "pl-3" : ""}`}>
        <div className="flex items-center gap-3">
          {child && brand ? (
            <BrandIcon provider={conversation.provider} size={14} />
          ) : child ? (
            <CornerDownRight aria-hidden size={14} className="shrink-0 text-ink-subtle" />
          ) : (
            <BrandIcon provider={conversation.provider} size={18} />
          )}
          <div className="min-w-0">
            <p className="flex items-center gap-2">
              <span className={`truncate text-ink ${child ? "" : "font-medium"}`}>
                {conversation.model || "Unknown"}
              </span>
              {side > 0 && (
                <Tip text="Subagents and side calls, counted in this row" tabStop={false}>
                  <button
                    type="button"
                    className="tag press inline-flex items-center gap-1 outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
                    aria-expanded={open}
                    aria-label={`${side} side ${side === 1 ? "conversation" : "conversations"}`}
                    onClick={onToggle}
                  >
                    <ChevronRight
                      aria-hidden
                      size={11}
                      className={`transition-transform ${open ? "rotate-90" : ""}`}
                    />
                    {side}
                  </button>
                </Tip>
              )}
              {conversation.verdict === "rewriting" && (
                <Pill
                  tone="warning"
                  icon={<RefreshCcw aria-hidden size={11} />}
                  tip="Rewrites its cache each turn instead of reading it"
                >
                  Rewriting
                </Pill>
              )}
              {conversation.moves > 0 && (
                <Pill
                  tone="neutral"
                  icon={<ArrowLeftRight aria-hidden size={11} />}
                  tip="Times moved. Each resends its prompt uncached"
                >
                  {conversation.moves}
                </Pill>
              )}
              {cold && (
                <Pill
                  tone="neutral"
                  icon={<Snowflake aria-hidden size={11} />}
                  tip={
                    <span className="flex flex-col">
                      <span>Idle past its {lifetime(conversation.cache_seconds ?? 0)} cache</span>
                      <span>Next request may change account</span>
                    </span>
                  }
                >
                  Cold
                </Pill>
              )}
            </p>
            <p className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-ink-subtle">
              <AccountLink authIndex={conversation.auth_index} name={name} />
              {elsewhere && (
                <Tip
                  text="Its next request goes to this account."
                  className="shrink-0 items-center gap-1.5"
                >
                  <ArrowRight aria-hidden size={12} />
                  {name(conversation.bound_auth_index ?? "")}
                </Tip>
              )}
              <span aria-hidden>·</span>
              <span className="font-mono text-[11px]">{shortId(conversation.session_id)}</span>
            </p>
          </div>
        </div>
      </td>
      <td className={`pr-4 ${child ? "py-2" : "py-3"}`}>
        <span className="flex items-center gap-2 tabular-nums text-ink-muted">
          <span
            aria-hidden
            className={`size-1.5 shrink-0 rounded-full ${isActive ? "bg-good" : "bg-line-strong"}`}
          />
          {last === null ? "–" : ago(last, now)}
          <span className="sr-only">{isActive ? "active" : "idle"}</span>
        </span>
      </td>
      <td
        className={`pr-4 text-right tabular-nums max-md:hidden ${child ? "py-2 text-ink-muted" : "py-3 text-ink"}`}
      >
        {total.requests.toLocaleString()}
      </td>
      <td
        className={`pr-4 text-right tabular-nums text-ink-muted max-md:hidden ${child ? "py-2" : "py-3"}`}
      >
        {compact(total.input_tokens)}
      </td>
      <td className={`pr-4 text-right tabular-nums text-ink-muted ${child ? "py-2" : "py-3"}`}>
        {percent(total.hit_rate * 100, 0)}
      </td>
      <td className={`text-right ${child ? "py-2" : "py-3"}`}>
        {onMove && (
          <Tip text={fixed || moveTip} tabStop={false}>
            <button
              type="button"
              className="icon-btn press text-ink-muted disabled:pointer-events-none disabled:opacity-35"
              aria-label={`Move the ${conversation.model} conversation`}
              disabled={fixed !== ""}
              onClick={onMove}
            >
              <ArrowLeftRight aria-hidden size={15} />
            </button>
          </Tip>
        )}
      </td>
    </tr>
  );
}

/** The short calls as one row: how many, and what they add up to. */
function ShortRow({
  count,
  total,
  last,
  now,
  open,
  onToggle,
}: {
  count: number;
  total: CacheTally;
  last: number;
  now: number;
  open: boolean;
  onToggle: () => void;
}) {
  const isActive = now - last <= ACTIVE_MS;
  return (
    <tr className="border-b border-line last:border-b-0">
      <td className="py-3 pr-4">
        <div className="flex items-center gap-3">
          <span className="flex size-[18px] shrink-0 items-center justify-center text-ink-subtle">
            <Ellipsis aria-hidden size={16} />
          </span>
          <div className="min-w-0">
            <p className="flex items-center gap-2">
              <span className="font-medium text-ink">Short calls</span>
              <Tip
                text={
                  <span className="flex flex-col">
                    <span>One or two requests each, like naming a chat</span>
                    <span>New conversations sit here until request 3</span>
                  </span>
                }
                tabStop={false}
              >
                <button
                  type="button"
                  className="tag press inline-flex items-center gap-1 outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
                  aria-expanded={open}
                  aria-label={`${count} short ${count === 1 ? "call" : "calls"}`}
                  onClick={onToggle}
                >
                  <ChevronRight
                    aria-hidden
                    size={11}
                    className={`transition-transform ${open ? "rotate-90" : ""}`}
                  />
                  {count}
                </button>
              </Tip>
            </p>
          </div>
        </div>
      </td>
      <td className="py-3 pr-4">
        <span className="flex items-center gap-2 tabular-nums text-ink-muted">
          <span
            aria-hidden
            className={`size-1.5 shrink-0 rounded-full ${isActive ? "bg-good" : "bg-line-strong"}`}
          />
          {ago(last, now)}
        </span>
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink max-md:hidden">
        {total.requests.toLocaleString()}
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink-muted max-md:hidden">
        {compact(total.input_tokens)}
      </td>
      <td className="py-3 pr-4 text-right tabular-nums text-ink-muted">
        {percent(total.hit_rate * 100, 0)}
      </td>
      <td />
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
  // A model nobody offers was refused before any account was asked.
  const unknown = problem.kind === "unknown_model";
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
        {unknown && <p className="mt-0.5 truncate text-xs text-ink-subtle">{problem.model}</p>}
        <p
          className={`mt-0.5 min-w-0 items-center gap-1.5 text-xs text-ink-subtle ${unknown ? "hidden" : "flex"}`}
        >
          <BrandIcon provider={problem.provider} size={12} className="shrink-0" />
          {moved && problem.from_auth_index && (
            <>
              <AccountLink authIndex={problem.from_auth_index} name={name} />
              <ArrowRight aria-hidden size={12} className="shrink-0" />
            </>
          )}
          <AccountLink authIndex={problem.auth_index} name={name} />
          {problem.model && (
            <span className="truncate max-sm:hidden">
              <span aria-hidden>· </span>
              {problem.model}
            </span>
          )}
          {!moved && problem.status ? <span className="shrink-0">· {problem.status}</span> : null}
        </p>
      </div>
      {moved && cause && (
        <Pill
          tone="neutral"
          icon={<cause.Icon aria-hidden size={11} />}
          tip={`Why it moved: ${cause.what}`}
        >
          {cause.label}
        </Pill>
      )}
      {unknown && back === 0 && (
        <Link
          to="/accounts"
          search={{ models: "open" }}
          className="link-more inline-flex shrink-0 items-center gap-1 no-underline"
        >
          Models
          <ArrowRight aria-hidden size={12} />
        </Link>
      )}
      {!moved && back > 0 && (
        <Pill
          tone={back === problem.count ? "good" : "neutral"}
          icon={<Check aria-hidden size={11} />}
          tip={unknown ? "Served since" : "Retried and went through"}
        >
          {unknown
            ? "Offered now"
            : back === problem.count
              ? "Recovered"
              : `${back} of ${problem.count}`}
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
  /** The account first in line for it, when the hub's order says. */
  next: string | undefined;
  name: (authIndex: string) => string;
  busy: boolean;
  error: string | undefined;
  onClose: () => void;
  onMove: () => void;
}) {
  const current = conversation.bound_auth_index || conversation.auth_index;
  const prompt =
    conversation.prompt_tokens ||
    (conversation.total.requests > 0
      ? conversation.total.input_tokens / conversation.total.requests
      : 0);
  // Where the hub would send it now; an account that rests in the meantime can change that.
  const where = next ? `From ${name(current)} to ${name(next)}.` : `Off ${name(current)}.`;
  return (
    <Modal
      open
      onClose={onClose}
      title={`Move ${conversation.model || "this conversation"}?`}
      description={`${where} ${prompt > 0 ? `Resends about ${compact(prompt)} tokens uncached.` : "Resends its prompt uncached."}`}
    >
      {error && (
        <p role="alert" className="mb-3 text-[13px] text-critical">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className="btn press" onClick={onClose}>
          Keep
        </button>
        <button
          type="button"
          className="btn btn-primary press"
          disabled={busy}
          aria-busy={busy}
          onClick={onMove}
        >
          <ButtonLabel busy={busy}>{busy ? "Moving…" : "Move"}</ButtonLabel>
        </button>
      </div>
    </Modal>
  );
}
