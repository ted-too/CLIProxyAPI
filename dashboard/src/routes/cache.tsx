import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { TriangleAlert } from "lucide-react";
import { useMemo, useState } from "react";

import { AppShell } from "@/components/app-shell";
import { DashboardFilterMenu } from "@/components/block/dashboard-shell";
import { Badge, Card, Empty, ProviderMark, Stat, Td, Th } from "@/components/ui";
import { compact, maskLabel, parseTime, percent, providerName, relative } from "@/lib/format";
import { cacheQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { CacheConversation, CacheReport } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const RANGES = [
  { value: "7", label: "Last 7 days" },
  { value: "14", label: "Last 14 days" },
  { value: "30", label: "Last 30 days" },
  { value: "90", label: "Last 90 days" },
];

type Search = { days?: string };

export const Route = createFileRoute("/cache")({
  validateSearch: (search: Record<string, unknown>): Search =>
    RANGES.some((range) => range.value === search["days"]) && search["days"] !== "7"
      ? { days: search["days"] as string }
      : {},
  component: CachePage,
});

type Day = { date: string; input: number; read: number; rate: number };

/** Every account's days added together, oldest first. */
function dailyTotals(report: CacheReport): Day[] {
  const days = new Map<string, { input: number; read: number }>();
  for (const account of report.accounts) {
    for (const day of account.days ?? []) {
      const total = days.get(day.date) ?? { input: 0, read: 0 };
      total.input += day.input_tokens;
      total.read += day.cache_read_tokens;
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

const VERDICTS: Record<
  string,
  { label: string; tone: "good" | "warning" | "critical"; title: string }
> = {
  healthy: { label: "Healthy", tone: "good", title: "Turns read their earlier prompt from cache." },
  moved: {
    label: "Moved",
    tone: "warning",
    title: "The conversation changed account and re-sent its history uncached.",
  },
  rewriting: {
    label: "Rewriting",
    tone: "critical",
    title: "The cache keeps being written again without being read.",
  },
};

function CachePage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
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

  return (
    <AppShell
      title="Cache"
      filters={
        <DashboardFilterMenu
          label="Period"
          value={days}
          options={RANGES}
          onValueChange={(value) =>
            void navigate({ search: value === "7" ? {} : { days: value }, replace: true })
          }
        />
      }
    >
      <div
        className={
          cache.isPlaceholderData
            ? "mx-auto flex w-full max-w-[1500px] flex-col gap-4 p-4 pt-0 opacity-60"
            : "mx-auto flex w-full max-w-[1500px] flex-col gap-4 p-4 pt-0"
        }
      >
        {cache.isError && !report && (
          <Empty title="The hub could not be reached">{cache.error.message}</Empty>
        )}
        {report && (
          <>
            <Card aria-label="Cache use over the period" className="px-6 py-5">
              <div className="flex flex-wrap items-start justify-between gap-x-10 gap-y-4">
                <div>
                  <h2 className="text-[15px] font-semibold text-ink">Input read from cache</h2>
                  <div className="mt-2 flex items-baseline gap-2">
                    <span className="text-5xl font-semibold tracking-tight text-ink">
                      {percent(report.total.hit_rate * 100, 1)}
                    </span>
                    <span className="text-sm text-ink-subtle">
                      of {compact(report.total.input_tokens)} input tokens
                    </span>
                  </div>
                </div>
                <div className="grid grid-cols-2 gap-x-10 gap-y-3 pt-1 sm:grid-cols-4">
                  <Stat label="Requests">{report.total.requests.toLocaleString()}</Stat>
                  <Stat label="Sent uncached" title="Input tokens billed at the full rate.">
                    {compact(report.total.uncached_tokens)}
                  </Stat>
                  <Stat label="Written to cache">{compact(report.total.cache_write_tokens)}</Stat>
                  <Stat
                    label="Conversations moved"
                    title="Times a conversation changed account, and the tokens it had to send again."
                  >
                    {report.moves} · {compact(report.resent_tokens)} re-sent
                  </Stat>
                </div>
              </div>
              <DayBars days={daily} />
            </Card>

            {(report.findings ?? []).length > 0 && (
              <Card aria-label="Findings" className="divide-y divide-line">
                {(report.findings ?? []).map((finding) => (
                  <div
                    key={`${finding.code}:${finding.session_id ?? finding.auth_index ?? ""}`}
                    className="flex items-start gap-3 px-5 py-3.5 text-[13px] leading-5"
                  >
                    <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
                    <p className="text-ink">{finding.message}</p>
                  </div>
                ))}
              </Card>
            )}

            <Card aria-label="Accounts">
              <h2 className="px-5 pb-2 pt-4 text-[15px] font-semibold text-ink">Accounts</h2>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[720px] border-collapse">
                  <thead>
                    <tr className="border-b border-line">
                      <Th>Account</Th>
                      <Th className="text-right">Requests</Th>
                      <Th className="text-right">Input</Th>
                      <Th className="w-[22%]">Read from cache</Th>
                      <Th className="text-right">Uncached</Th>
                      <Th className="text-right">Cache writes</Th>
                      <Th className="text-right">Last hour</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.accounts.map((account) => (
                      <tr key={account.auth_index} className="border-b border-line last:border-b-0">
                        <Td>
                          <span className="flex items-center gap-2">
                            <ProviderMark
                              provider={account.provider}
                              className="size-3.5 shrink-0"
                            />
                            <span className="truncate font-medium">
                              {maskLabel(account.label, showEmails)}
                            </span>
                          </span>
                        </Td>
                        <Td className="text-right tabular-nums">
                          {account.total.requests.toLocaleString()}
                        </Td>
                        <Td className="text-right tabular-nums">
                          {compact(account.total.input_tokens)}
                        </Td>
                        <Td>
                          <Share value={account.total.hit_rate * 100} />
                        </Td>
                        <Td className="text-right tabular-nums">
                          {compact(account.total.uncached_tokens)}
                        </Td>
                        <Td className="text-right tabular-nums">
                          {compact(account.total.cache_write_tokens)}
                        </Td>
                        <Td className="text-right tabular-nums text-ink-muted">
                          {account.last_hour && account.last_hour.requests > 0
                            ? percent(account.last_hour.hit_rate * 100, 0)
                            : "No requests"}
                        </Td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {report.accounts.length === 0 && <Empty title="No requests in this period" />}
            </Card>

            <Card aria-label="Conversations">
              <h2 className="px-5 pb-2 pt-4 text-[15px] font-semibold text-ink">
                Recent conversations
              </h2>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[860px] border-collapse">
                  <thead>
                    <tr className="border-b border-line">
                      <Th>Last active</Th>
                      <Th>Model</Th>
                      <Th>Account</Th>
                      <Th className="text-right">Requests</Th>
                      <Th className="text-right">Input</Th>
                      <Th className="w-[18%]">Read from cache</Th>
                      <Th className="text-right">Cold turns</Th>
                      <Th>State</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.conversations.map((conversation) => (
                      <ConversationRow
                        key={conversation.session_id}
                        conversation={conversation}
                        labels={labels}
                        now={now}
                        showEmails={showEmails}
                      />
                    ))}
                  </tbody>
                </table>
              </div>
              {report.conversations.length === 0 && <Empty title="No conversations yet" />}
            </Card>
            {!report.persisted && (
              <p className="px-1 text-xs text-ink-subtle">
                The hub's store is off, so these tallies last only until it restarts.
              </p>
            )}
          </>
        )}
      </div>
    </AppShell>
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
    <tr className="border-b border-line last:border-b-0">
      <Td className="whitespace-nowrap text-ink-muted">
        {last === null ? "Unknown" : relative(last, now)}
      </Td>
      <Td>
        <span className="flex items-center gap-2">
          <ProviderMark provider={conversation.provider} className="size-3.5 shrink-0" />
          <span
            className="truncate font-mono text-xs"
            title={`${providerName(conversation.provider)} · ${(conversation.models ?? []).join(", ")}`}
          >
            {(conversation.models ?? []).join(", ") || "Unknown"}
          </span>
        </span>
      </Td>
      <Td className="max-w-48 truncate text-ink-muted" title={accounts.join(", ")}>
        {accounts.join(", ") || "Unknown"}
      </Td>
      <Td className="text-right tabular-nums">{conversation.total.requests.toLocaleString()}</Td>
      <Td className="text-right tabular-nums">{compact(conversation.total.input_tokens)}</Td>
      <Td>
        <Share value={conversation.total.hit_rate * 100} />
      </Td>
      <Td
        className="text-right tabular-nums"
        title={`${conversation.cold_requests.account_changed} after an account change, ${conversation.cold_requests.idle_gap} after an idle gap, ${conversation.cold_requests.unexplained} unexplained`}
      >
        {cold}
      </Td>
      <Td>
        {verdict ? (
          <Badge tone={verdict.tone} title={verdict.title}>
            {verdict.label}
          </Badge>
        ) : (
          <Badge>{conversation.verdict}</Badge>
        )}
      </Td>
    </tr>
  );
}

/** A share of input as a number and a thin bar. */
function Share({ value }: { value: number }) {
  const clamped = Math.max(0, Math.min(100, value));
  return (
    <div className="flex items-center gap-3">
      <span className="w-11 shrink-0 text-right tabular-nums">{percent(clamped, 0)}</span>
      <span className="relative h-1.5 flex-1 overflow-hidden rounded-full text-(--series-3)">
        <span aria-hidden className="absolute inset-0 bg-current opacity-15" />
        <span
          aria-hidden
          className="absolute inset-y-0 left-0 rounded-full bg-current"
          style={{ width: `${clamped}%` }}
        />
      </span>
    </div>
  );
}

const shortDay = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  timeZone: "UTC",
});

/** Share of input read from cache, one bar per day. Days are the hub's UTC days. */
function DayBars({ days }: { days: Day[] }) {
  const [active, setActive] = useState<string | null>(null);
  if (days.length === 0) return null;
  const height = 120;
  const current = days.find((day) => day.date === active);
  return (
    <figure className="mt-6">
      <figcaption className="mb-2 flex items-baseline justify-between text-[13px] text-ink-muted">
        <span>Share read from cache, by day (UTC)</span>
        <span className="tabular-nums text-ink" role="status">
          {current
            ? `${shortDay.format(Date.parse(current.date))}: ${percent(current.rate, 1)} of ${compact(current.input)} tokens`
            : ""}
        </span>
      </figcaption>
      <div
        className="flex items-end gap-1 border-b border-line"
        style={{ height }}
        onPointerLeave={() => setActive(null)}
      >
        {days.map((day) => (
          <button
            key={day.date}
            type="button"
            aria-label={`${shortDay.format(Date.parse(day.date))}: ${percent(day.rate, 1)} read from cache of ${compact(day.input)} input tokens`}
            onPointerEnter={() => setActive(day.date)}
            onFocus={() => setActive(day.date)}
            onBlur={() => setActive(null)}
            className="group flex h-full min-w-0 flex-1 items-end justify-center outline-none"
          >
            <span
              className="w-full max-w-6 rounded-t-[4px] bg-(--series-3) opacity-80 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
              style={{ height: `${Math.max(day.rate, day.input > 0 ? 1.5 : 0)}%` }}
            />
          </button>
        ))}
      </div>
      <div className="mt-1.5 flex justify-between text-[11px] text-ink-subtle">
        <span>{shortDay.format(Date.parse((days[0] as Day).date))}</span>
        {days.length > 1 && <span>{shortDay.format(Date.parse((days.at(-1) as Day).date))}</span>}
      </div>
    </figure>
  );
}
