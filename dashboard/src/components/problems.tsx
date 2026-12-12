import {
  ArrowRightLeft,
  CircleSlash,
  FileWarning,
  Flame,
  Hourglass,
  KeyRound,
  PackageSearch,
  Scissors,
  ServerCrash,
  Unplug,
  type LucideIcon,
} from "lucide-react";

type KindMeta = {
  /** One or two words for a row. */
  label: string;
  /** The same in a sentence: "3 rate limited". */
  plural: string;
  Icon: LucideIcon;
  tone: "warning" | "critical" | "neutral" | "info";
  /** What it means, for a tip. */
  what: string;
};

const KINDS: Record<string, KindMeta> = {
  rate_limited: {
    label: "Rate limited",
    plural: "rate limited",
    Icon: Hourglass,
    tone: "warning",
    what: "The provider said the account had hit a limit.",
  },
  auth: {
    label: "Refused",
    plural: "refused",
    Icon: KeyRound,
    tone: "critical",
    what: "The provider would not accept the account's sign-in.",
  },
  overloaded: {
    label: "Overloaded",
    plural: "overloaded",
    Icon: Flame,
    tone: "warning",
    what: "The provider had no capacity.",
  },
  upstream: {
    label: "Provider error",
    plural: "provider errors",
    Icon: ServerCrash,
    tone: "critical",
    what: "The provider failed on its side.",
  },
  request: {
    label: "Bad request",
    plural: "bad requests",
    Icon: FileWarning,
    tone: "neutral",
    what: "Bad request; any account would refuse it.",
  },
  truncated: {
    label: "Cut off",
    plural: "cut off",
    Icon: Scissors,
    tone: "warning",
    what: "The answer stopped before its end.",
  },
  network: {
    label: "No answer",
    plural: "unanswered",
    Icon: Unplug,
    tone: "critical",
    what: "The provider did not answer.",
  },
  moved: {
    label: "Moved",
    plural: "moved",
    Icon: ArrowRightLeft,
    tone: "info",
    what: "Changed account. Next prompt sent uncached.",
  },
};

KINDS["unknown_model"] = {
  label: "Unknown model",
  plural: "unknown models",
  Icon: PackageSearch,
  tone: "warning",
  what: "No account offers this model.",
};

const UNKNOWN: KindMeta = {
  label: "Failed",
  plural: "failed",
  Icon: CircleSlash,
  tone: "critical",
  what: "A request failed.",
};

/** How a kind of problem is shown: a word or two, an icon, and how loud. */
export function problemKind(kind: string): KindMeta {
  return KINDS[kind] ?? UNKNOWN;
}
