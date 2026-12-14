import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const factoryKeys = {
  all: (wsId: string) => ["factory", wsId] as const,
};

/** The floor is a live view with no realtime event of its own, so it polls. */
export const FACTORY_POLL_MS = 15_000;

export const factoryOptions = (wsId: string) =>
  queryOptions({
    queryKey: factoryKeys.all(wsId),
    queryFn: () => api.getFactory(),
    enabled: !!wsId,
    refetchInterval: FACTORY_POLL_MS,
  });
