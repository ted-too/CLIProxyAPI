import { LayoutGrid } from "lucide-react";

import { BrandIcon } from "@/components/ui";
import { providerName } from "@/lib/format";
import { cn } from "@/lib/utils";

type ProviderTabsProps = {
  /** Providers in the order shown, with how many accounts each has. */
  providers: { provider: string; count: number }[];
  /** A provider, or "all". */
  value: string;
  onChange: (value: string) => void;
};

/** Chooses which provider the page shows, each with its own logo and account count. */
export function ProviderTabs({ providers, value, onChange }: ProviderTabsProps) {
  const total = providers.reduce((sum, item) => sum + item.count, 0);
  const tabs = [
    { id: "all", label: "All", count: total },
    ...providers.map((item) => ({
      id: item.provider,
      label: providerName(item.provider),
      count: item.count,
    })),
  ];
  return (
    <div role="tablist" aria-label="Provider" className="flex flex-wrap items-center gap-1.5">
      {tabs.map((tab) => {
        const active = tab.id === value;
        return (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={active}
            onClick={() => onChange(tab.id)}
            className={cn(
              "press inline-flex h-10 items-center gap-2 rounded-xl border px-3.5 text-[15px] font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-line-strong",
              active
                ? "border-line-strong bg-fill-strong text-ink"
                : "border-transparent text-ink-muted hover:bg-fill hover:text-ink",
            )}
          >
            {tab.id === "all" ? (
              <LayoutGrid aria-hidden size={17} strokeWidth={1.8} />
            ) : (
              <BrandIcon provider={tab.id} size={18} />
            )}
            {tab.label}
            <span className="ml-0.5 text-[13px] font-normal tabular-nums text-ink-subtle">
              {tab.count}
            </span>
          </button>
        );
      })}
    </div>
  );
}
