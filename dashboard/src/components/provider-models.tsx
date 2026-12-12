import { Check, ChevronDown, Sparkles } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";

import { Tip, TipRows } from "@/components/ui";
import { shortWhen } from "@/lib/format";
import { contextSize, modelMark, newModels, sortedModels, type ModelMark } from "@/lib/providers";
import type { ProviderModel, ProviderReport } from "@/lib/types";

/** The word beside a model that sets it apart. */
function MarkWord({ mark }: { mark: ModelMark | null }) {
  if (mark === "new")
    return (
      <span className="inline-flex items-center gap-1 text-xs text-ink-muted">
        <Sparkles aria-hidden size={11} />
        New
      </span>
    );
  if (mark === "only") return <span className="truncate text-xs text-ink-subtle">1 account</span>;
  if (mark === "unlisted")
    return <span className="truncate text-xs text-ink-subtle">Unconfirmed</span>;
  return null;
}

/** What a model's tip says: its size, who serves it, and what sets it apart. */
function modelRows(
  model: ProviderModel,
  provider: ProviderReport,
  mark: ModelMark | null,
  name: (authIndex: string) => string,
  now: number,
): { label: string; value: ReactNode }[] {
  const rows: { label: string; value: ReactNode }[] = [];
  if (model.context_length)
    rows.push({ label: "Context", value: contextSize(model.context_length) });
  const levels = model.reasoning ?? [];
  if (levels.length > 0)
    rows.push({
      label: "Reasoning",
      value: levels.length === 1 ? levels[0] : `${levels[0]} to ${levels[levels.length - 1]}`,
    });
  if (provider.accounts > 1)
    rows.push({
      label: "Accounts",
      value:
        model.accounts.length === 1
          ? `Only ${name(model.accounts[0] ?? "")}`
          : model.accounts.length === provider.accounts
            ? `All ${provider.accounts}`
            : `${model.accounts.length} of ${provider.accounts}`,
    });
  if (mark === "new" && model.first_seen)
    rows.push({ label: "First seen", value: shortWhen(model.first_seen * 1000, now) });
  if (mark === "unlisted") rows.push({ label: "Listed by", value: "No account" });
  return rows;
}

function ModelRow({
  model,
  provider,
  name,
  now,
}: {
  model: ProviderModel;
  provider: ProviderReport;
  name: (authIndex: string) => string;
  now: number;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1200);
    return () => clearTimeout(timer);
  }, [copied]);
  const mark = modelMark(model, provider, now);
  const rows = modelRows(model, provider, mark, name, now);
  const title = model.display_name && model.display_name !== model.id ? model.display_name : "";
  // Three tracks, so sizes and words line up down a column.
  const row = (
    <button
      type="button"
      className="group grid h-8 w-full grid-cols-[minmax(0,1fr)_2.5rem_5.5rem] items-center gap-x-3 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
      aria-label={`Copy ${model.id}`}
      onClick={() => {
        void navigator.clipboard?.writeText(model.id).then(() => setCopied(true));
      }}
    >
      <span className="truncate text-[13px] text-ink-muted group-hover:text-ink">{model.id}</span>
      <span className="text-right text-xs tabular-nums text-ink-subtle">
        {contextSize(model.context_length)}
      </span>
      {copied ? (
        <span className="inline-flex items-center gap-1 text-xs text-good">
          <Check aria-hidden size={11} />
          Copied
        </span>
      ) : (
        <MarkWord mark={mark} />
      )}
    </button>
  );
  return (
    <li className="flex min-w-0 max-w-[400px]">
      {title || rows.length > 0 ? (
        <Tip
          tabStop={false}
          className="w-full min-w-0"
          text={
            <span className="flex flex-col gap-1.5">
              {title && <span>{title}</span>}
              {rows.length > 0 && <TipRows rows={rows} />}
            </span>
          }
        >
          {row}
        </Tip>
      ) : (
        row
      )}
    </li>
  );
}

/**
 * The models a provider offers, at the foot of its card. Closed, it is a
 * count and any model that appeared lately; open, the whole list.
 */
export function ProviderModels({
  provider,
  name,
  now,
  open,
  onToggle,
}: {
  provider: ProviderReport;
  name: (authIndex: string) => string;
  now: number;
  open: boolean;
  onToggle: () => void;
}) {
  const models = sortedModels(provider, now);
  const fresh = newModels(provider, now);
  return (
    <div className="border-t border-line">
      <button
        type="button"
        className="flex h-12 w-full items-center gap-3 text-left outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
        aria-expanded={open}
        onClick={onToggle}
      >
        <span className="text-[13px] font-medium text-ink">Models</span>
        <span className="text-[13px] tabular-nums text-ink-subtle">{models.length}</span>
        {/* News, not a fault: plain text, unlike the pills that mark trouble. */}
        {!open && fresh.length > 0 && (
          <span className="flex min-w-0 items-center gap-1.5 text-xs text-ink-muted">
            <Sparkles aria-hidden size={11} className="shrink-0" />
            <span className="truncate">
              {fresh.length === 1 ? `New ${fresh[0]?.id}` : `${fresh.length} new`}
            </span>
          </span>
        )}
        <ChevronDown
          aria-hidden
          size={14}
          className={`ml-auto shrink-0 text-ink-subtle transition-transform ${open ? "rotate-180" : ""}`}
        />
      </button>
      {open && (
        <ul className="grid grid-cols-1 gap-x-10 pb-3 md:grid-cols-2 xl:grid-cols-3">
          {models.map((model) => (
            <ModelRow key={model.id} model={model} provider={provider} name={name} now={now} />
          ))}
        </ul>
      )}
    </div>
  );
}
