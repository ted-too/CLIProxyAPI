import type { QueryClient } from "@tanstack/react-query";
import { createRouter } from "@tanstack/react-router";

import { routeTree } from "./routeTree.gen";

/** Where the hub serves the dashboard. Every path under it returns the same page. */
export const BASE_PATH = "/dashboard";

export function createAppRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    trailingSlash: "never",
    // The page lives under BASE_PATH. Done by hand instead of with `basepath`
    // so the first page is /dashboard, not /dashboard/.
    rewrite: {
      input: ({ url }) => {
        if (url.pathname === BASE_PATH || url.pathname.startsWith(`${BASE_PATH}/`)) {
          url.pathname = url.pathname.slice(BASE_PATH.length) || "/";
        }
        return url;
      },
      output: ({ url }) => {
        url.pathname = url.pathname === "/" ? BASE_PATH : `${BASE_PATH}${url.pathname}`;
        return url;
      },
    },
    context: { queryClient },
    defaultPreload: "intent",
    scrollRestoration: true,
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
