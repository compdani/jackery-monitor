/**
 * Explicit "reload now" signal a parent hands to child cards (replaces the old
 * `refreshTick` counter prop that children read inside `$effect`s).
 */
export type ReloadSignal = {
  /** Calls `fn` on every `emit()`; returns the unsubscribe function (usable as an onMount cleanup). */
  subscribe(fn: () => void): () => void;
};

export function createReloadSignal(): ReloadSignal & { emit(): void } {
  const listeners = new Set<() => void>();
  return {
    subscribe(fn) {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    emit() {
      for (const fn of listeners) fn();
    },
  };
}
