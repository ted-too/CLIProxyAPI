const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** 1 decimal under 10, none above: 3.7%, 42%, 555%. */
export function percent(value: number, digits?: number): string {
  const places =
    digits ?? (Math.abs(value) < 10 && Math.abs(value - Math.round(value)) >= 0.05 ? 1 : 0);
  return `${value.toFixed(places)}%`;
}

/** "12 min", "15h 49m", "2d 18h", "27 days". */
export function duration(ms: number): string {
  const abs = Math.abs(ms);
  if (abs < MINUTE) return "under a minute";
  if (abs < HOUR) return `${Math.round(abs / MINUTE)} min`;
  if (abs < 2 * DAY) return `${Math.floor(abs / HOUR)}h ${Math.floor((abs % HOUR) / MINUTE)}m`;
  if (abs < 7 * DAY) {
    const hours = Math.floor((abs % DAY) / HOUR);
    return hours === 0 ? `${Math.floor(abs / DAY)} days` : `${Math.floor(abs / DAY)}d ${hours}h`;
  }
  return `${Math.round(abs / DAY)} days`;
}

const dayTime = new Intl.DateTimeFormat(undefined, {
  weekday: "short",
  hour: "numeric",
  minute: "2-digit",
});
const shortDate = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

export const formatDate = (ms: number) => shortDate.format(ms);
/** "Fri 23", whatever order the locale would put them in. */
export const formatWeekday = (ms: number) => `${weekday.format(ms)} ${new Date(ms).getDate()}`;
const timeOfDay = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
/** "Thu 17, 8:31 am": a moment on a chart that spans more than one week. */
export const formatMoment = (ms: number) => `${formatWeekday(ms)}, ${timeOfDay.format(ms)}`;

/** "in 3h 2m" or "4 min ago". */
export function relative(ms: number, now: number): string {
  const delta = ms - now;
  if (Math.abs(delta) < MINUTE) return "just now";
  return delta > 0 ? `in ${duration(delta)}` : `${duration(delta)} ago`;
}

/** 1,284 / 12.9K / 4.2M / 1.1B */
export function compact(value: number): string {
  const abs = Math.abs(value);
  if (abs < 10_000) return Math.round(value).toLocaleString();
  if (abs < 1_000_000) return `${(value / 1000).toFixed(abs < 100_000 ? 1 : 0)}K`;
  if (abs < 1_000_000_000) return `${(value / 1_000_000).toFixed(abs < 100_000_000 ? 1 : 0)}M`;
  return `${(value / 1_000_000_000).toFixed(1)}B`;
}

const dollars = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});

/** $1,416.19 / $0.22 / <$0.01 for anything under a cent that is not nothing. */
export function money(value: number): string {
  if (value > 0 && value < 0.005) return "<$0.01";
  return dollars.format(value);
}

/** A price as it is said: $200, or $19.99 when there are cents. */
export function price(value: number): string {
  return Number.isInteger(value) ? "$" + value.toLocaleString("en-US") : money(value);
}

/** A price per million tokens, which can be a fraction of a cent: $3, $0.30, $0.075. */
export function rate(value: number): string {
  if (Number.isInteger(value)) return "$" + value.toLocaleString("en-US");
  const cents = value.toFixed(2);
  return "$" + (Number(cents) === value ? cents : String(value));
}

/** A round sum for an axis or a bar label: $944 / $1.2K / $12K. */
export function roundMoney(value: number): string {
  if (value >= 10_000) return "$" + Math.round(value / 1000) + "K";
  if (value >= 1000) return "$" + (value / 1000).toFixed(1).replace(/\.0$/, "") + "K";
  if (value >= 10 || value === 0) return "$" + Math.round(value);
  return money(value);
}

/**
 * Hides most of an address, domain included: "ted@2labs.io" becomes "te•••@2•••".
 * The first letters stay so accounts can still be told apart. Other labels
 * are returned as they are.
 */
export function maskLabel(label: string, show: boolean): string {
  if (show) return label;
  const at = label.indexOf("@");
  if (at <= 0) return label;
  return `${label.slice(0, Math.min(2, at))}•••@${label.slice(at + 1, at + 2)}•••`;
}

export function parseTime(value: string | undefined | null): number | null {
  if (!value) return null;
  const ms = Date.parse(value);
  return Number.isNaN(ms) || ms <= 0 ? null : ms;
}

export const PROVIDER_NAMES: Record<string, string> = {
  claude: "Claude",
  antigravity: "Antigravity",
  codex: "Codex",
  gemini: "Gemini",
};

export function providerName(provider: string): string {
  return PROVIDER_NAMES[provider] ?? provider.charAt(0).toUpperCase() + provider.slice(1);
}

/** A day as a date field holds it, "2027-01-11", in local time. */
export function dayOf(ms: number): string {
  const date = new Date(ms);
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

/** The last moment of a date field's day, in local time, as an ISO time. Empty for no day. */
export function endOfDay(day: string): string {
  const [year, month, date] = day.split("-").map(Number);
  if (!year || !month || !date) return "";
  return new Date(year, month - 1, date, 23, 59, 59).toISOString();
}

/** A cache lifetime in seconds, in the one unit it is set in: "3 min", "1 h". */
export function lifetime(seconds: number): string {
  if (seconds < 3600) return `${Math.max(1, Math.round(seconds / 60))} min`;
  return `${Math.round(seconds / 360) / 10} h`;
}

/** How long ago, in as few characters as it takes: "now", "2m", "3h", "5d". */
export function ago(ms: number, now: number): string {
  const delta = Math.abs(now - ms);
  if (delta < MINUTE) return "now";
  if (delta < HOUR) return `${Math.floor(delta / MINUTE)}m`;
  if (delta < 2 * DAY) return `${Math.floor(delta / HOUR)}h`;
  return `${Math.floor(delta / DAY)}d`;
}

/** A span of time in its two largest units: "1h 35m", "2d 9h", "12m". */
export function span(ms: number): string {
  const abs = Math.abs(ms);
  if (abs < HOUR) return `${Math.max(1, Math.round(abs / MINUTE))}m`;
  if (abs < DAY) return `${Math.floor(abs / HOUR)}h ${Math.floor((abs % HOUR) / MINUTE)}m`;
  return `${Math.floor(abs / DAY)}d ${Math.floor((abs % DAY) / HOUR)}h`;
}

/** A moment, as short as it can be said: the time today, the weekday this week, the date beyond. */
export function shortWhen(ms: number, now: number): string {
  if (new Date(ms).toDateString() === new Date(now).toDateString()) return timeOfDay.format(ms);
  return Math.abs(ms - now) < 6 * DAY ? dayTime.format(ms) : shortDate.format(ms);
}

/**
 * "claude-mythos-5-2" as "Mythos 5.2". Only Claude IDs are reworded: they put
 * the family before the version. Any other ID is shown as it is.
 */
export function modelName(id: string): string {
  if (!id.startsWith("claude-")) return id;
  const words: string[] = [];
  const version: string[] = [];
  for (const part of id.slice("claude-".length).split("-")) {
    if (/^\d{8}$/.test(part)) continue;
    if (/^\d+$/.test(part)) version.push(part);
    else words.push(part.charAt(0).toUpperCase() + part.slice(1));
  }
  return [...words, version.join(".")].filter(Boolean).join(" ");
}

/** "A", "A and B", "A, B and C". */
export function listOf(items: string[]): string {
  if (items.length <= 1) return items[0] ?? "";
  return `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;
}
