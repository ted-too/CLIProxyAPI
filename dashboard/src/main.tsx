import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { ApiError } from "./lib/api";
import { BASE_PATH, createAppRouter } from "./router";
import "./styles.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // A rejected key will be rejected again; anything else is worth two more tries.
      retry: (failures, error) =>
        !(error instanceof ApiError && error.status === 401) && failures < 2,
      refetchOnWindowFocus: true,
    },
  },
});

// The hub also serves this page at its old address; move on to the real one.
if (!window.location.pathname.startsWith(BASE_PATH))
  window.history.replaceState(null, "", `${BASE_PATH}/`);

const router = createAppRouter(queryClient);

const root = document.querySelector("#root");
if (!root) throw new Error("The page has no #root element.");

createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
