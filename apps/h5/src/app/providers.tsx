import { useRealtimeConnection } from "@hq/web-core";
import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { queryClient, realtime, session } from "@/shared/api";

function RealtimeConnection() {
  useRealtimeConnection(realtime, session);
  return null;
}

export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <RealtimeConnection />
      {children}
    </QueryClientProvider>
  );
}
