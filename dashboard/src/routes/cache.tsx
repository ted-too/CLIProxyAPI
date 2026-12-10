import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowLeftRight, DatabaseZap, PenLine, Send } from "lucide-react";
import { useId, useMemo, type CSSProperties } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import { Shell } from "@/components/shell";
import { BrandAvatar, Empty, Kpi, Pill, providerColor } from "@/components/ui";
import { compact, maskLabel, parseTime, percent, providerName, relative } from "@/lib/format";
import { cacheQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { CacheConversation, CacheReport } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const RANGES = [
  { id: "7", label: "7 days" },
  { id: "14", label: "14 days" },
  { id: "30", label: "30 days" },
  { id: "90", label: "90 days" },
];

type Search = { days?: string };

export const Route = createFileRoute("/cache")({
  validateSearch: (search: Record<string, unknown>): Search =>
    RANGES.some((range) => range.id === search["days"]) && search["days"] !== "7"
      ? { days: search["days"] as string }
      : {},
  component: CachePage,
});

type Day = { date: string; input: number; read: number; uncached: number; rate: number };

/** Every account's days added together, oldest first. */
function dailyTotals(report: CacheReport): Day[] {
  const days = new Map<string, { input: number; read: number; uncached: number }>();
  for (const account of report.accounts) {
    for (const day of account.days ?? []) {
      const total = days.get(day.date) ?? { input: 0, read: 0, uncached: 0 };
      total.input += day.input_tokens;
      total.read += day.cache_read_tokens;
      total.uncached += day.uncached_tokens;
      days.set(day.date, total);
    }
  }
  return [...days]
    .map(([date, total]) => ({
      date,
      ...total,
      rate: total.input > 0 ? (total.read / total.input) * 100 : 0,
    }))
    .toSorted((a, b) => a.date.localeCompare(b.date));
}

const VERDICTS: Record<string, { label: string; tone: "good" | "warning" | "bad"; title: string }> =
  {
    healthy: {
      label: "Healthy",
      tone: "good",
      title: "Turns read their earlier prompt from cache.",
    },
    moved: {
      label: "Moved",
      tone: "warning",
      title: "The conversation changed account and re-sent its history uncached.",
    },
    rewriting: {
      label: "Rewriting",
      tone: "bad",
      title: "The cache keeps being written again without being read.",
    },
  };

const shortDay = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  timeZone: "UTC",
});

function CachePage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const id = useId();
  const days = search.days ?? "7";
  const { showEmails } = useSession();
  const now = useNow();
  const cache = useQuery(cacheQuery(Number(days)));
  const report = cache.data;
  const daily = useMemo(() => (report ? dailyTotals(report) : []), [report]);
  const labels = useMemo(
    () => new Map((report?.accounts ?? []).map((account) => [account.auth_index, account.label])),
    [report],
  );
  const accounts = (report?.accounts ?? []).toSorted(
    (a, b) => b.total.input_tokens - a.total.input_tokens,
  );

  return (
    <Shell title="Cache">
      <div className="page-content" style={cache.isPlaceholderData ? { opacity: 0.6 } : undefined}>
        <header className="page-head enter" style={{ "--i": 1 } as CSSProperties}>
          <div className="page-head-text">
            <h1 className="page-title">Cache</h1>
            <p className="page-sub">
              How much of each prompt was read from cache rather than sent again
            </p>
          </div>
          <Segmented
            label="Period"
            value={days}
            onChange={(value) =>
              void navigate({ search: value === "7" ? {} : { days: value }, replace: true })
            }
            options={RANGES}
          />
        </header>

        {cache.isError && !report && (
          <Empty title="The hub could not be reached">{cache.error.message}</Empty>
        )}

        {report && (
          <>
            <ul className="stats" aria-label="Key figures">
              <Kpi
                index={0}
                label="Read from cache"
                icon={<DatabaseZap size={16} strokeWidth={1.7} />}
                value={report.total.hit_rate * 100}
                format={(value) => `${value.toFixed(1)}%`}
                note={`of ${compact(report.total.input_tokens)} tokens`}
                spark={daily.map((day) => day.rate)}
                sparkTone={report.total.hit_rate < 0.7 ? "bad" : "good"}
              />
              <Kpi
                index={1}
                label="Sent uncached"
                icon={<Send size={16} strokeWidth={1.7} />}
                value={compact(report.total.uncached_tokens)}
                note={`${report.total.requests.toLocaleString()} requests`}
                spark={daily.map((day) => day.uncached)}
                title="Input tokens billed at the full rate."
              />
              <Kpi
                index={2}
                label="Written to cache"
                icon={<PenLine size={16} strokeWidth={1.7} />}
                value={compact(report.total.cache_write_tokens)}
              />
              <Kpi
                index={3}
                label="Conversations moved"
                icon={<ArrowLeftRight size={16} strokeWidth={1.7} />}
                value={report.moves}
                note={
                  report.resent_tokens > 0
                    ? `${compact(report.resent_tokens)} tokens re-sent`
                    : "nothing re-sent"
                }
                title="Times a conversation changed account and had to send its history again."
              />
            </ul>

            <div className="overview-grid">
              <section
                className="card enter"
                style={{ "--i": 3 } as CSSProperties}
                aria-labelledby={`${id}-days`}
              >
                <header className="card-head">
                  <h2 id={`${id}-days`} className="card-title">
                    Read from cache, by day
                  </h2>
                  <span className="text-xs text-ink-subtle">UTC days</span>
                </header>
                <DayChart days={daily} />
              </section>

              <section
                className="card enter"
                style={{ "--i": 3.5 } as CSSProperties}
                aria-labelledby={`${id}-accounts`}
              >
                <header className="card-head">
                  <h2 id={`${id}-accounts`} className="card-title">
                    Accounts
                  </h2>
                </header>
                {accounts.length === 0 ? (
                  <p className="text-[13px] text-ink-subtle">No requests in this period.</p>
                ) : (
                  <ol className="leaders">
                    {accounts.map((account, row) => (
                      <li
                        key={account.auth_index}
                        className="leader"
                        style={
                          { "--row": row, "--c": providerColor(account.provider) } as CSSProperties
                        }
                      >
                        <BrandAvatar provider={account.provider} size={32} />
                        <div className="leader-main">
                          <div className="leader-line">
                            <span className="leader-name">
                              {maskLabel(account.label, showEmails)}
                            </span>
                            <span className="leader-count">
                              {percent(account.total.hit_rate * 100, 0)} read
                            </span>
                          </div>
                          <div className="share" aria-hidden="true">
                            <span
                              className="share-fill"
                              style={{ "--share": account.total.hit_rate } as CSSProperties}
                            />
                          </div>
                          <div className="leader-meta">
                            <span className="tag">
                              {account.total.requests.toLocaleString()} requests
                            </span>
                            <span className="tag">{compact(account.total.input_tokens)} in</span>
                            <span className="leader-pct">
                              {compact(account.total.uncached_tokens)} uncached
                            </span>
                          </div>
                        </div>
                      </li>
                    ))}
                  </ol>
                )}
              </section>
            </div>

            {(report.findings ?? []).length > 0 && (
              <section
                className="block enter"
                style={{ "--i": 4 } as CSSProperties}
                aria-labelledby={`${id}-findings`}
              >
                <div className="block-head">
                  <h2 id={`${id}-findings`} className="block-title">
                    Worth a look
                  </h2>
                </div>
                <ul className="pr-list">
                  {(report.findings ?? []).map((finding) => (
                    <li
                      key={`${finding.code}:${finding.session_id ?? finding.auth_index ?? ""}`}
                      className="pr-row"
                    >
                      <div className="pr-text">
                        <p className="pr-sub">{finding.message}</p>
                      </div>
                      <Pill tone="warning">Check</Pill>
                    </li>
                  ))}
                </ul>
              </section>
            )}

            <section
              className="block enter"
              style={{ "--i": 4.5 } as CSSProperties}
              aria-labelledby={`${id}-conversations`}
            >
              <div className="block-head">
                <h2 id={`${id}-conversations`} className="block-title">
                  Recent conversations
                </h2>
              </div>
              {report.conversations.length === 0 ? (
                <p className="text-[13px] text-ink-subtle">No conversations yet.</p>
              ) : (
                <ul className="pr-list">
                  {report.conversations.map((conversation) => (
                    <ConversationRow
                      key={conversation.session_id}
                      conversation={conversation}
                      labels={labels}
                      now={now}
                      showEmails={showEmails}
                    />
                  ))}
                </ul>
              )}
            </section>
            {!report.persisted && (
              <p className="text-xs text-ink-subtle">
                The hub's store is off, so these tallies last only until it restarts.
              </p>
            )}
          </>
        )}
      </div>
    </Shell>
  );
}

function ConversationRow({
  conversation,
  labels,
  now,
  showEmails,
}: {
  conversation: CacheConversation;
  labels: Map<string, string>;
  now: number;
  showEmails: boolean;
}) {
  const verdict = VERDICTS[conversation.verdict];
  const cold =
    conversation.cold_requests.account_changed +
    conversation.cold_requests.idle_gap +
    conversation.cold_requests.unexplained;
  const last = parseTime(conversation.last_at);
  const accounts = (conversation.accounts ?? []).map((id) =>
    maskLabel(labels.get(id) ?? id.slice(0, 8), showEmails),
  );
  return (
    <li className="pr-row">
      <BrandAvatar provider={conversation.provider} />
      <div className="pr-text">
        <p className="pr-title">
          {(conversation.models ?? []).join(", ") || providerName(conversation.provider)}
        </p>
        <p className="pr-sub">
          {accounts.join(", ") || "Unknown account"} ·{" "}
          {conversation.total.requests.toLocaleString()} requests ·{" "}
          {compact(conversation.total.input_tokens)} tokens in
          {cold > 0 && ` · ${cold} cold ${cold === 1 ? "turn" : "turns"}`}
          {last !== null && ` · ${relative(last, now)}`}
        </p>
      </div>
      <span className="text-[13px] tabular-nums text-ink-muted">
        {percent(conversation.total.hit_rate * 100, 0)} read
      </span>
      {verdict ? (
        <Pill tone={verdict.tone} title={verdict.title}>
          {verdict.label}
        </Pill>
      ) : (
        <Pill tone="neutral">{conversation.verdict}</Pill>
      )}
    </li>
  );
}

/** Share of input read from cache, one bar per day, in the block's chart. */
function DayChart({ days }: { days: Day[] }) {
  if (days.length === 0)
    return <p className="text-[13px] text-ink-subtle">No requests in this period.</p>;
  const summary = days
    .map((day) => `${shortDay.format(Date.parse(day.date))} ${Math.round(day.rate)}%`)
    .join(", ");
  const every = Math.ceil(days.length / 10);
  return (
    <figure
      className="chart"
      role="img"
      aria-label={`Percent of input read from cache per day: ${summary}`}
    >
      <div className="chart-grid" aria-hidden="true">
        {[100, 50, 0].map((value) => (
          <span key={value} data-value={`${value}%`} />
        ))}
      </div>
      <ol
        className="chart-cols"
        aria-hidden="true"
        style={{ "--cols": days.length } as CSSProperties}
      >
        {days.map((day, index) => (
          <li key={day.date} className="chart-col" style={{ "--col": index } as CSSProperties}>
            <div
              className="bar-wrap has-tip tip-top"
              data-tip={`${shortDay.format(Date.parse(day.date))} · ${percent(day.rate, 1)} of ${compact(day.input)} tokens`}
              style={{ height: `${Math.max(day.rate, day.input > 0 ? 2 : 0)}%`, width: 24 }}
            >
              <div className="bar">
                <span
                  className="bar-seg"
                  style={{ flexGrow: 1, "--c": "var(--series-3)" } as CSSProperties}
                />
              </div>
            </div>
            <span className="chart-label">
              {index % every === 0 ? shortDay.format(Date.parse(day.date)) : ""}
            </span>
          </li>
        ))}
      </ol>
    </figure>
  );
}
