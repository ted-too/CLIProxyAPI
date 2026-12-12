import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";

import { api } from "./api";
import type { QuotaReport } from "./types";

const SECOND = 1000;

// The page re-reads what the hub already knows every few seconds while it is
// visible; that asks no provider. Providers are only asked when someone looks:
// on arriving at the page or returning to the tab, and then at most once per
// the hub's own minimum interval. The Refresh button reads everything.
export const quotaQuery = queryOptions({
  queryKey: ["quota"],
  queryFn: () => api.quota("none"),
  refetchInterval: 20 * SECOND,
  staleTime: 10 * SECOND,
});

export const historyQuery = (days: number) =>
  queryOptions({
    queryKey: ["quota-history", days],
    queryFn: () => api.history(days),
    refetchInterval: 60 * SECOND,
    staleTime: 30 * SECOND,
    placeholderData: (previous) => previous,
  });

export const cacheQuery = (days: number) =>
  queryOptions({
    queryKey: ["cache", days],
    queryFn: () => api.cache(days),
    refetchInterval: 30 * SECOND,
    staleTime: 15 * SECOND,
    placeholderData: (previous) => previous,
  });

/** Tokens and their list-price cost over the last so many days. */
export const usageQuery = (days: number) =>
  queryOptions({
    queryKey: ["usage", days],
    queryFn: () => api.usage(days),
    refetchInterval: 30 * SECOND,
    staleTime: 15 * SECOND,
    placeholderData: (previous) => previous,
  });

/** What ran in the last so many minutes, and what went wrong in the last day. */
export const activityQuery = (minutes = 60) =>
  queryOptions({
    queryKey: ["activity", minutes],
    queryFn: () => api.activity(minutes),
    refetchInterval: 15 * SECOND,
    staleTime: 8 * SECOND,
    placeholderData: (previous) => previous,
  });

/** What each provider offers. It changes when an account's model list is read, every few hours. */
export const providersQuery = queryOptions({
  queryKey: ["providers"],
  queryFn: api.providers,
  refetchInterval: 60 * SECOND,
  staleTime: 30 * SECOND,
});

export const credentialsQuery = queryOptions({
  queryKey: ["credentials"],
  queryFn: api.credentials,
  refetchInterval: 30 * SECOND,
  staleTime: 15 * SECOND,
});

let lastLook = 0;

/** Quota as the hub knows it, asking it to catch up on stale accounts when the page is looked at. */
export function useQuota() {
  const client = useQueryClient();
  const query = useQuery(quotaQuery);
  const interval = (query.data?.min_refresh_interval_seconds ?? 300) * SECOND;
  useEffect(() => {
    const look = () => {
      if (document.visibilityState !== "visible" || Date.now() - lastLook < interval) return;
      lastLook = Date.now();
      // The hub answers at once and reads stale accounts in the background;
      // the regular refetch picks the new numbers up.
      api
        .quota("due")
        .then((report) => client.setQueryData<QuotaReport>(quotaQuery.queryKey, report))
        .catch(() => undefined);
    };
    look();
    document.addEventListener("visibilitychange", look);
    window.addEventListener("focus", look);
    return () => {
      document.removeEventListener("visibilitychange", look);
      window.removeEventListener("focus", look);
    };
  }, [client, interval]);
  return query;
}

/** Reads every account from its provider now. */
export function useRefreshQuota() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api.quota("all"),
    onSuccess: (report) => {
      lastLook = Date.now();
      client.setQueryData<QuotaReport>(quotaQuery.queryKey, report);
      void client.invalidateQueries({ queryKey: ["quota-history"] });
    },
  });
}
