import { useSyncExternalStore } from "react";
import { getSessionSnapshot, subscribeSession, type SessionSnapshot } from "./session";

/** Subscribe to session changes (login / logout / active-org switch). */
export function useSession(): SessionSnapshot {
  return useSyncExternalStore(subscribeSession, getSessionSnapshot);
}
