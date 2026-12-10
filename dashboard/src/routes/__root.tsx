import type { QueryClient } from "@tanstack/react-query";
import { Outlet, createRootRouteWithContext } from "@tanstack/react-router";

import { SignIn } from "@/components/sign-in";
import { useSession } from "@/lib/session";

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: Root,
});

function Root() {
  const { key } = useSession();
  return key ? <Outlet /> : <SignIn />;
}
