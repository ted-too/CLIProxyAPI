import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";

import { Modal } from "@/components/modal";
import { ButtonLabel } from "@/components/ui";
import { api } from "@/lib/api";
import { providerName } from "@/lib/format";
import type { ModelPrice, UsageModel } from "@/lib/types";

const KINDS = [
  { id: "input", label: "Input", needed: true },
  { id: "output", label: "Output", needed: true },
  { id: "cache_read", label: "Cache read", needed: false },
  { id: "cache_write", label: "Cache write", needed: false },
] as const;
type Kind = (typeof KINDS)[number]["id"];

/** A typed price as a number; null when it is not one the hub takes. */
function parse(text: string): number | null {
  const typed = text.trim().replace(/^\$/, "").replaceAll(",", "");
  const value = Number(typed);
  return typed !== "" && Number.isFinite(value) && value >= 0 && value <= 1_000_000 ? value : null;
}

/**
 * The owner's price for a model, in dollars a million tokens. It is for a
 * model the price list does not have; a cache price left empty is the input
 * price.
 */
export function ModelPriceDialog({ model, onClose }: { model: UsageModel; onClose: () => void }) {
  const id = useId();
  const client = useQueryClient();
  const held = model.own_price;
  // A cache price the same as input was never typed, so its field stays empty.
  const start = (kind: Kind) =>
    !held || (kind.startsWith("cache") && held[kind] === held.input) ? "" : String(held[kind]);
  const [text, setText] = useState<Record<Kind, string>>({
    input: start("input"),
    output: start("output"),
    cache_read: start("cache_read"),
    cache_write: start("cache_write"),
  });
  const save = useMutation({
    mutationFn: (price: ModelPrice | null) => api.setModelPrice(model.model, price),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["usage"] });
      onClose();
    },
  });

  // The dialog takes focus as it opens, so the first field asks for it just after.
  const first = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const timer = setTimeout(() => first.current?.focus(), 80);
    return () => clearTimeout(timer);
  }, []);

  const input = parse(text.input);
  const output = parse(text.output);
  const wrong = (kind: Kind) => text[kind].trim() !== "" && parse(text[kind]) === null;
  const ready = input !== null && output !== null && !KINDS.some((kind) => wrong(kind.id));
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!ready || save.isPending) return;
    const read = parse(text.cache_read);
    const write = parse(text.cache_write);
    save.mutate({
      input,
      output,
      ...(read !== null ? { cache_read: read } : {}),
      ...(write !== null ? { cache_write: write } : {}),
    });
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={model.model}
      description={`${providerName(model.provider)} · dollars per million tokens`}
    >
      <form onSubmit={submit} className="flex flex-col gap-5">
        <div className="grid grid-cols-2 gap-x-3 gap-y-4">
          {KINDS.map((kind, index) => (
            <label key={kind.id} htmlFor={`${id}-${kind.id}`} className="flex flex-col gap-1.5">
              <span className="flex items-baseline justify-between text-xs">
                <span className="text-ink-muted">{kind.label}</span>
                {!kind.needed && <span className="text-ink-subtle">Optional</span>}
              </span>
              <span
                className={`flex h-9 items-center gap-1.5 rounded-lg border bg-panel px-2.5 text-[13px] focus-within:ring-2 focus-within:ring-line-strong ${
                  wrong(kind.id) ? "border-critical" : "border-line focus-within:border-line-strong"
                }`}
              >
                <span aria-hidden className="text-ink-subtle">
                  $
                </span>
                <input
                  id={`${id}-${kind.id}`}
                  inputMode="decimal"
                  autoComplete="off"
                  {...(index === 0 ? { ref: first } : {})}
                  aria-invalid={wrong(kind.id)}
                  // An empty cache price is the input price.
                  placeholder={kind.needed ? "–" : text.input.trim() || "–"}
                  className="w-0 min-w-0 flex-1 bg-transparent tabular-nums text-ink outline-none placeholder:text-ink-subtle disabled:opacity-60"
                  disabled={save.isPending}
                  value={text[kind.id]}
                  onChange={(event) => setText({ ...text, [kind.id]: event.target.value })}
                />
              </span>
            </label>
          ))}
        </div>
        {save.isError && (
          <p role="alert" className="text-[13px] text-critical">
            {save.error.message}
          </p>
        )}
        <div className="flex items-center justify-between gap-2">
          {held ? (
            <button
              type="button"
              className="btn press"
              disabled={save.isPending}
              onClick={() => save.mutate(null)}
            >
              Remove price
            </button>
          ) : (
            <span />
          )}
          <button
            type="submit"
            className="btn btn-primary press"
            disabled={!ready || save.isPending}
            aria-busy={save.isPending}
          >
            <ButtonLabel busy={save.isPending}>Save</ButtonLabel>
          </button>
        </div>
      </form>
    </Modal>
  );
}
