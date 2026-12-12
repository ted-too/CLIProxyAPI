import { noteAnswer, noteUnreachable } from "./hub-info";
import { getSession, updateSession } from "./session";
import type {
  ActivityReport,
  CacheReport,
  CredentialList,
  ProvidersReport,
  QuotaHistory,
  QuotaReport,
  ModelPrice,
  UsageReport,
} from "./types";

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

const BASE = "/v8/management";

async function request<T>(
  path: string,
  init: RequestInit = {},
  key = getSession().key,
): Promise<T> {
  let response: Response;
  try {
    response = await fetch(BASE + path, {
      ...init,
      headers: {
        Authorization: `Bearer ${key}`,
        ...(init.body ? { "Content-Type": "application/json" } : {}),
        ...init.headers,
      },
    });
  } catch (error) {
    noteUnreachable();
    throw error;
  }
  // The hub sits behind a proxy that still answers when the hub itself is
  // gone, with a gateway error and none of the hub's headers.
  const fromHub = response.headers.has("X-CPA-VERSION") || response.status < 500;
  if (!fromHub) {
    noteUnreachable();
    throw new ApiError(response.status, "The hub is not answering.");
  }
  noteAnswer(response.headers);
  if (!response.ok) {
    let message = `The hub answered ${response.status}.`;
    try {
      const body = (await response.json()) as { error?: string; message?: string };
      message = body.error ?? body.message ?? message;
    } catch {
      // Not JSON; keep the status line.
    }
    // A rejected key ends the session so the sign-in screen can ask again.
    if (response.status === 401 && key === getSession().key) updateSession({ key: "" });
    throw new ApiError(response.status, message);
  }
  return (await response.json()) as T;
}

/** Lists the hub may send as null are made empty, so the pages need not check. */
function tidyQuota(report: QuotaReport): QuotaReport {
  return {
    ...report,
    accounts: (report.accounts ?? []).map((account) => ({
      ...account,
      windows: account.windows ?? [],
      banked_resets: account.banked_resets ?? [],
    })),
    routing: (report.routing ?? []).map((routing) => ({ ...routing, order: routing.order ?? [] })),
    recommendations: report.recommendations ?? [],
  };
}

function tidyHistory(history: QuotaHistory): QuotaHistory {
  return {
    ...history,
    accounts: (history.accounts ?? []).map((account) => ({
      ...account,
      windows: (account.windows ?? []).map((window) => ({
        ...window,
        points: window.points ?? [],
      })),
    })),
  };
}

function tidyCache(report: CacheReport): CacheReport {
  return { ...report, accounts: report.accounts ?? [], conversations: report.conversations ?? [] };
}

/** How hard the hub should look before answering a quota request. */
export type QuotaRefresh = "none" | "due" | "all";

export const api = {
  /** Checks a key without storing it. */
  verifyKey: (key: string) => request<QuotaReport>("/routing/quota?refresh=none", {}, key),
  quota: (refresh: QuotaRefresh) =>
    request<QuotaReport>(`/routing/quota?refresh=${refresh}`).then(tidyQuota),
  history: (days: number) =>
    request<QuotaHistory>(`/routing/quota/history?days=${days}`).then(tidyHistory),
  cache: (days: number) =>
    request<CacheReport>(`/observability/cache?days=${days}&limit=100`).then(tidyCache),
  /** Tokens served and what they would have cost at list prices. Asks no provider. */
  usage: (days: number) =>
    request<UsageReport>(`/observability/usage?days=${days}`).then((report) => ({
      ...report,
      days: (report.days ?? []).map((day) => ({ ...day, providers: day.providers ?? [] })),
      providers: report.providers ?? [],
      models: report.models ?? [],
      accounts: report.accounts ?? [],
    })),
  /** What the hub can read from each provider and the models it offers. Asks no provider. */
  providers: () =>
    request<ProvidersReport>("/providers").then((report) => ({
      ...report,
      providers: (report.providers ?? []).map((provider) => ({
        ...provider,
        models: provider.models ?? [],
      })),
    })),
  /** Conversations of the last so many minutes and problems of the last day. Asks no provider. */
  activity: (minutes: number) =>
    request<ActivityReport>(`/observability/activity?minutes=${minutes}&hours=24`).then(
      (report) => ({
        ...report,
        conversations: report.conversations ?? [],
        // A request its client gave up on is not a problem. The hub stopped
        // listing those; this drops the ones it stored before it did.
        problems: (report.problems ?? []).filter((problem) => problem.status !== 499),
      }),
    ),
  /** Lets a conversation go from its account, so its next request is routed afresh. */
  releaseConversation: (sessionId: string) =>
    request<unknown>("/routing/conversations/release", {
      method: "POST",
      body: JSON.stringify({ session_id: sessionId }),
    }),
  credentials: () => request<CredentialList>("/credentials"),
  /** Removes an account from the hub. It can be added again by signing in. */
  removeCredential: (name: string) =>
    request<unknown>(`/credentials?name=${encodeURIComponent(name)}`, { method: "DELETE" }),
  /** The keys clients use to reach the hub. */
  accessKeys: () => request<string[]>("/config/access/api-keys"),
  setAccessKeys: (keys: string[]) =>
    request<unknown>("/config/access/api-keys", { method: "PUT", body: JSON.stringify(keys) }),
  /** Sets how big an account's plan is: 5 for a "5x" plan. */
  setSize: (authIndex: string, size: number) =>
    request<unknown>("/routing/quota/size", {
      method: "PUT",
      body: JSON.stringify({ auth_index: authIndex, size }),
    }),
  /** When the owner says an account stops for good; null clears it. */
  setEnd: (authIndex: string, endsAt: string | null) =>
    request<unknown>("/routing/quota/end", {
      method: "PUT",
      body: JSON.stringify({ auth_index: authIndex, ends_at: endsAt }),
    }),
  /** The owner's price for a model, used before the list's; null gives it back to the list. */
  setModelPrice: (model: string, price: ModelPrice | null) =>
    request<unknown>("/observability/usage/price", {
      method: "PUT",
      body: JSON.stringify({ model, ...price }),
    }),
  /** What the owner pays for an account a month, in US dollars; null clears it. */
  setCost: (authIndex: string, monthlyCost: number | null) =>
    request<unknown>("/routing/quota/cost", {
      method: "PUT",
      body: JSON.stringify({ auth_index: authIndex, monthly_cost: monthlyCost }),
    }),
  setCredentialDisabled: (name: string, disabled: boolean) =>
    request<unknown>("/credentials/status", {
      method: "PATCH",
      body: JSON.stringify({ name, disabled }),
    }),
  clearCooldown: (authIndex: string) =>
    request<unknown>("/routing/cooldown/reset", {
      method: "POST",
      body: JSON.stringify({ auth_index: authIndex }),
    }),
  startSignIn: (provider: string) =>
    request<{ url?: string; state?: string; status?: string }>(
      `/oauth/auth-url?provider=${provider}&is_webui=true`,
    ),
  signInStatus: (state: string) =>
    request<{ status: "ok" | "wait" | "error"; error?: string }>(
      `/oauth/status?state=${encodeURIComponent(state)}`,
    ),
  finishSignIn: (provider: string, redirectUrl: string) =>
    request<{ status: string; error?: string }>("/oauth/callback", {
      method: "POST",
      body: JSON.stringify({ provider, redirect_url: redirectUrl }),
    }),
};
