import { useMutation } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";

import { DashboardButton } from "@/components/block/dashboard-shell";
import { api } from "@/lib/api";
import { updateSession, useSession } from "@/lib/session";

/** Asks for the hub's management key and keeps it in this browser. */
export function SignIn() {
  const { theme } = useSession();
  const [key, setKey] = useState("");
  const verify = useMutation({
    mutationFn: (candidate: string) => api.verifyKey(candidate),
    onSuccess: (_report, candidate) => updateSession({ key: candidate }),
  });

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
  }, [theme]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (key.trim()) verify.mutate(key.trim());
  };

  return (
    <main className="obsidian-dashboard-shell flex min-h-dvh items-center justify-center bg-surface px-6">
      <form
        onSubmit={submit}
        className="w-full max-w-sm rounded-xl border border-line bg-panel p-6"
      >
        <h1 className="text-base font-semibold text-ink">Sign in to the hub</h1>
        <p className="mt-1 text-[13px] leading-5 text-ink-muted">
          Enter the management key. It is kept in this browser only.
        </p>
        <label htmlFor="management-key" className="mt-5 block text-[13px] font-medium text-ink">
          Management key
        </label>
        <input
          id="management-key"
          type="password"
          autoComplete="current-password"
          autoFocus
          value={key}
          onChange={(event) => setKey(event.target.value)}
          aria-invalid={verify.isError}
          aria-describedby={verify.isError ? "management-key-error" : undefined}
          className="mt-1.5 h-9 w-full rounded-lg border border-line-strong bg-control px-3 font-mono text-sm text-ink outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
        />
        {verify.isError && (
          <p id="management-key-error" role="alert" className="mt-2 text-[13px] text-critical">
            {verify.error.message}
          </p>
        )}
        <DashboardButton
          type="submit"
          variant="primary"
          size="md"
          className="mt-5 w-full justify-center"
          disabled={verify.isPending || !key.trim()}
        >
          {verify.isPending ? "Checking…" : "Sign in"}
        </DashboardButton>
      </form>
    </main>
  );
}
