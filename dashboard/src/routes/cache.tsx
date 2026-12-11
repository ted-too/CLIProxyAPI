import { useQuery } from "@tanstack/react-query";
import { Link, createFileRoute, stripSearchParams, useNavigate } from "@tanstack/react-router";
import { RefreshCcw } from "lucide-react";
import { useId, useMemo, type CSSProperties, type ReactNode } from "react";

import { Digits, Segmented } from "@/components/analytics-dashboard/ui";
import { PageHeader } from "@/components/page-header";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { BrandAvatar, BrandIcon, Empty, Loading, Tip, providerColor } from "@/components/ui";
import { compact, lifetime, maskLabel, percent } from "@/lib/format";
import { cacheQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { CacheLifetime, CacheReport } from "@/lib/types";

const RANGES = [
  { id: "7", label: "7 days" },
  { id: "14", label: "14 days" },
  { id: "30", label: "30 days" },
  { id: "90", label: "90 days" },
];

const DAY_CHOICES = new Set([7, 14, 30, 90]);

type Search = { days?: number };

export const Route = createFileRoute("/cache")({
  validateSearch: (search: Record<string, unknown>): Search =>
    DAY_CHOICES.has(Number(search["days"])) ? { days: Number(search["days"]) } : {},
  search: { middlewares: [stripSearchParams({ days: 7 })] },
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

const shortDay = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  timeZone: "UTC",
});

/** What the models table says about how long a model's prompts stay cached, and why. */
function cacheLasts(entry: CacheLifetime | undefined): { label: string; tip: string } {
  const named = Object.entries(entry?.written_seconds ?? {})
    .map(([seconds, tokens]) => ({ seconds: Number(seconds), tokens }))
    .filter((write) => write.tokens > 0)
    .sort((a, b) => a.seconds - b.seconds);
  const written = named.reduce((sum, write) => sum + write.tokens, 0);
  if (written > 0) {
    const shares = named
      .map(
        (write) => `${percent((write.tokens / written) * 100, 0)} for ${lifetime(write.seconds)}`,
      )
      .join(", ");
    return {
      label:
        named.length === 1
          ? lifetime(named[0].seconds)
          : `${lifetime(named[0].seconds)} – ${lifetime(named[named.length - 1].seconds)}`,
      tip: `Set by each request. Of what was written, ${shares}. A conversation keeps its account for as long as most of its own prompt lasts.`,
    };
  }
  if (entry?.known) {
    return {
      label: lifetime(entry.seconds),
      tip: "Learned from your traffic: turns come back uncached after a longer pause. A conversation quiet for longer than this goes to whichever account is next in line.",
    };
  }
  return {
    label: "–",
    tip: "Not known yet. The hub learns it from how turns come back after a pause. Until then a conversation keeps its account.",
  };
}

function CachePage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const id = useId();
  const days = search.days ?? 7;
  const { showEmails } = useSession();
  const cache = useQuery(cacheQuery(days));
  const report = cache.data;
  const daily = useMemo(() => (report ? dailyTotals(report) : []), [report]);
  const labels = useMemo(
    () => new Map((report?.accounts ?? []).map((account) => [account.auth_index, account.label])),
    [report],
  );
  // Conversations are listed on the Activity page; here they only put a name to a finding.
  // A finding is about a conversation; one that has been quiet for a day is
  // history, and Activity no longer lists it.
  const generated = Date.parse(report?.generated_at ?? "");
  const findings = (report?.findings ?? [])
    .map((finding) => ({
      finding,
      conversation: report?.conversations.find((entry) => entry.session_id === finding.session_id),
    }))
    .filter(
      ({ conversation }) =>
        !conversation || !(generated - Date.parse(conversation.last_at) > 24 * 3_600_000),
    );
  const accounts = (report?.accounts ?? []).toSorted(
    (a, b) => b.total.input_tokens - a.total.input_tokens,
  );

  return (
    <Shell title="Cache">
      <div className="page-content" style={cache.isPlaceholderData ? { opacity: 0.6 } : undefined}>
        <PageHeader
          title="Cache"
          sub="Prompt tokens read from cache instead of sent again"
          actions={
            <Segmented
              label="Period"
              value={String(days)}
              onChange={(value) =>
                void navigate({ search: { days: Number(value) }, replace: true })
              }
              options={RANGES}
            />
          }
        />

        {cache.isPending && <Loading what="cache use" />}
        {cache.isError && !report && (
          <Empty title="The hub could not be reached">{cache.error.message}</Empty>
        )}

        {report && (
          <>
            <section
              className="card enter mb-4 p-6!"
              style={{ "--i": 2 } as CSSProperties}
              aria-label="Cache use over the period"
            >
              <div className="flex flex-wrap items-end justify-between gap-x-12 gap-y-4">
                <div className="flex items-baseline gap-2.5">
                  <Digits
                    value={report.total.hit_rate * 100}
                    format={(value) => `${value.toFixed(1)}%`}
                    className="text-5xl font-semibold tracking-tight text-ink"
                  />
                  <span className="text-sm text-ink-muted">
                    of {compact(report.total.input_tokens)} tokens from cache
                  </span>
                </div>
                <dl className="grid grid-cols-2 gap-x-10 gap-y-3 sm:grid-cols-4">
                  <Figure label="Requests">{report.total.requests.toLocaleString()}</Figure>
                  <Figure label="Sent uncached" title="Input tokens billed at the full rate.">
                    {compact(report.total.uncached_tokens)}
                  </Figure>
                  <Figure
                    label="Written to cache"
                    title="Tokens stored so later turns can read them back."
                  >
                    {compact(report.total.cache_write_tokens)}
                  </Figure>
                  <Figure
                    label="Conversations moved"
                    title="Times a conversation changed account and had to send its history again."
                  >
                    {report.moves}
                    {report.resent_tokens > 0 && (
                      <span className="font-normal text-ink-muted">
                        {" "}
                        · {compact(report.resent_tokens)} re-sent
                      </span>
                    )}
                  </Figure>
                </dl>
              </div>
            </section>

            <div className="overview-grid mb-4">
              <section
                className="card enter"
                style={{ "--i": 3 } as CSSProperties}
                aria-labelledby={`${id}-days`}
              >
                <header className="card-head">
                  <h2 id={`${id}-days`} className="card-title">
                    Sent uncached, by day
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
                            <Link
                              to="/accounts"
                              search={{ focus: account.auth_index }}
                              className="leader-name no-underline hover:underline"
                            >
                              {maskLabel(account.label, showEmails)}
                            </Link>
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

            {(report.models ?? []).length > 0 && (
              <section
                className="card enter mb-4 p-6!"
                style={{ "--i": 3.8 } as CSSProperties}
                aria-labelledby={`${id}-models`}
              >
                <h2 id={`${id}-models`} className="mb-3 text-[15px] font-semibold text-ink">
                  Models
                </h2>
                <div className="overflow-x-auto">
                  <table className="w-full min-w-[760px] border-collapse text-[13px]">
                    <thead>
                      <tr className="border-b border-line text-left text-xs text-ink-subtle">
                        <th scope="col" className="py-2 pr-4 font-normal">
                          Model
                        </th>
                        <th scope="col" className="w-28 py-2 pr-4 text-right font-normal">
                          Requests
                        </th>
                        <th scope="col" className="w-28 py-2 pr-4 text-right font-normal">
                          Tokens in
                        </th>
                        <th scope="col" className="w-28 py-2 pr-4 text-right font-normal">
                          Uncached
                        </th>
                        <th scope="col" className="w-28 py-2 pr-4 text-right font-normal">
                          Out
                        </th>
                        <th scope="col" className="w-28 py-2 pr-4 text-right font-normal">
                          Cache lasts
                        </th>
                        <th scope="col" className="w-[260px] py-2 pl-6 font-normal">
                          From cache
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {(report.models ?? []).map((entry) => {
                        const lasts = cacheLasts(
                          report.cache_lifetimes?.find(
                            (l) => l.provider === entry.provider && l.model === entry.model,
                          ),
                        );
                        return (
                          <tr
                            key={`${entry.provider}:${entry.model}`}
                            className="border-b border-line last:border-b-0"
                          >
                            <td className="py-2.5 pr-4">
                              <span className="flex items-center gap-2">
                                <BrandIcon provider={entry.provider} size={14} />
                                <span className="truncate font-medium text-ink">
                                  {entry.model || "Other"}
                                </span>
                              </span>
                            </td>
                            <td className="py-2.5 pr-4 text-right tabular-nums text-ink">
                              {entry.total.requests.toLocaleString()}
                            </td>
                            <td className="py-2.5 pr-4 text-right tabular-nums text-ink">
                              {compact(entry.total.input_tokens)}
                            </td>
                            <td className="py-2.5 pr-4 text-right tabular-nums text-ink-muted">
                              {compact(entry.total.uncached_tokens)}
                            </td>
                            <td className="py-2.5 pr-4 text-right tabular-nums text-ink-muted">
                              {compact(entry.total.output_tokens)}
                            </td>
                            <td className="py-2.5 pr-4 text-right tabular-nums text-ink-muted">
                              <Tip text={lasts.tip} className="justify-end">
                                {lasts.label}
                              </Tip>
                            </td>
                            <td className="py-2.5 pl-6">
                              <span className="flex items-center gap-3">
                                <span className="w-9 shrink-0 tabular-nums text-ink">
                                  {percent(entry.total.hit_rate * 100, 0)}
                                </span>
                                <span
                                  className="relative h-1.5 flex-1 rounded-full"
                                  style={{ color: providerColor(entry.provider) }}
                                >
                                  <span
                                    aria-hidden
                                    className="absolute inset-0 rounded-full bg-current opacity-15"
                                  />
                                  <span
                                    aria-hidden
                                    className="absolute inset-y-0 left-0 rounded-full bg-current"
                                    style={{
                                      width: `${Math.min(100, entry.total.hit_rate * 100)}%`,
                                    }}
                                  />
                                </span>
                              </span>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </section>
            )}

            {findings.length > 0 && (
              <section
                className="card enter mb-4 p-6!"
                style={{ "--i": 4 } as CSSProperties}
                aria-labelledby={`${id}-findings`}
              >
                <h2 id={`${id}-findings`} className="mb-1 text-[15px] font-semibold text-ink">
                  Worth a look
                </h2>
                <ul className="divide-y divide-line">
                  {findings.map(({ finding, conversation }) => (
                    <li
                      key={`${finding.code}:${finding.session_id ?? finding.auth_index ?? ""}`}
                      className="flex items-center gap-3 py-3"
                    >
                      <Tip text={finding.message}>
                        <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-warning/15 text-warning">
                          <RefreshCcw aria-hidden size={16} />
                        </span>
                      </Tip>
                      <div className="min-w-0 flex-1">
                        <p className="text-[13px] font-medium text-ink">
                          {finding.code === "cache_rewriting" ? "Rewriting its cache" : "Check"}
                        </p>
                        <p className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-ink-subtle">
                          {conversation ? (
                            <>
                              <BrandIcon provider={conversation.provider} size={12} />
                              <span className="truncate">
                                {(conversation.models ?? []).join(", ") || "Unknown model"} ·{" "}
                                {(conversation.accounts ?? [])
                                  .map((index) =>
                                    maskLabel(labels.get(index) ?? index.slice(0, 8), showEmails),
                                  )
                                  .join(", ")}{" "}
                                · {percent(conversation.total.hit_rate * 100, 0)} from cache
                              </span>
                            </>
                          ) : (
                            <span className="truncate">{finding.message}</span>
                          )}
                        </p>
                      </div>
                      {finding.session_id && (
                        <Link
                          to="/activity"
                          search={{ show: "all", since: 24, focus: finding.session_id }}
                          className="link-more no-underline"
                        >
                          Open
                        </Link>
                      )}
                    </li>
                  ))}
                </ul>
              </section>
            )}

            {!report.persisted && (
              <p className="text-xs text-ink-subtle">
                The hub's store is off, so these tallies last only until it restarts.
              </p>
            )}
          </>
        )}
        <StatusBar />
      </div>
    </Shell>
  );
}

/** Tokens sent uncached each day as bars, with the share read from cache above each. */
function DayChart({ days }: { days: Day[] }) {
  if (days.length === 0)
    return <p className="text-[13px] text-ink-subtle">No requests in this period.</p>;
  const peak = Math.max(1, ...days.map((day) => day.uncached));
  const every = Math.ceil(days.length / 10);
  const summary = days
    .map(
      (day) =>
        `${shortDay.format(Date.parse(day.date))}: ${compact(day.uncached)} uncached, ${Math.round(day.rate)}% read from cache`,
    )
    .join("; ");
  return (
    <figure role="img" aria-label={`Tokens sent uncached per day. ${summary}`}>
      <div className="flex h-[210px] items-end gap-1.5 border-b border-line">
        {days.map((day) => (
          <div
            key={day.date}
            className="group flex h-full min-w-0 flex-1 flex-col items-center justify-end gap-1.5"
            title={`${shortDay.format(Date.parse(day.date))}: ${compact(day.uncached)} tokens uncached, ${percent(day.rate, 1)} of ${compact(day.input)} read from cache`}
          >
            {days.length <= 14 && (
              <span className="text-[11px] tabular-nums text-ink-muted">
                {percent(day.rate, 0)}
              </span>
            )}
            <span
              className="w-full max-w-6 rounded-t-[4px] bg-(--series-1) opacity-85 transition-opacity group-hover:opacity-100"
              style={{
                height: `${Math.max((day.uncached / peak) * 78, day.input > 0 ? 1.5 : 0)}%`,
              }}
            />
          </div>
        ))}
      </div>
      <div className="mt-1.5 flex gap-1.5">
        {days.map((day, index) => (
          <span
            key={day.date}
            className="min-w-0 flex-1 truncate text-center text-[11px] text-ink-subtle"
          >
            {index % every === 0 ? shortDay.format(Date.parse(day.date)) : ""}
          </span>
        ))}
      </div>
      <figcaption className="mt-3 text-xs text-ink-subtle">
        Bars are tokens sent at the full rate; the tallest is {compact(peak)}. The figure above each
        is the share of that day's input read from cache.
      </figcaption>
    </figure>
  );
}

function Figure({
  label,
  title,
  children,
}: {
  label: string;
  title?: string;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0" title={title}>
      <dt className="text-xs text-ink-subtle">{label}</dt>
      <dd className="mt-0.5 text-[15px] font-medium leading-6 text-ink">{children}</dd>
    </div>
  );
}
