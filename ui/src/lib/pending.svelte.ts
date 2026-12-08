/**
 * Shared optimistic / in-flight UI state.
 *
 * Every optimistic toggle in the dashboard follows the same shape: remember the
 * value the user asked for (optionally only for a while), show it instead of
 * the server's value, and forget it once the server catches up, the request
 * fails, or the entry expires. `PendingMap` is that shape; `BusyKeys` is the
 * "request in flight for this key" companion used to disable buttons.
 *
 * Users: live store output ports, LiveTab EcoFlow ports / unified-solar /
 * load-source prefs, and `createKasaPlugToggle`.
 */

type Entry<V> = { value: V; until: number };

export class PendingMap<V> {
  #entries = $state<Record<string, Entry<V>>>({});

  /** Optimistic value for `key`, or undefined when absent or expired. */
  get(key: string, now = Date.now()): V | undefined {
    const e = this.#entries[key];
    return e && e.until > now ? e.value : undefined;
  }

  /** True while an entry exists for `key`, even if it has expired but not yet been settled. */
  has(key: string): boolean {
    return key in this.#entries;
  }

  /** Remember `value` for `key`; `ttlMs` omitted keeps it until settled or deleted. */
  set(key: string, value: V, ttlMs = Infinity, now = Date.now()): void {
    this.#entries[key] = { value, until: now + ttlMs };
  }

  delete(key: string): void {
    if (key in this.#entries) delete this.#entries[key];
  }

  clear(): void {
    for (const key of Object.keys(this.#entries)) delete this.#entries[key];
  }

  /** Drop `key` once `caughtUp(value)` holds or the entry has expired. */
  settle(key: string, caughtUp: (value: V) => boolean, now = Date.now()): void {
    const e = this.#entries[key];
    if (e && (caughtUp(e.value) || e.until <= now)) delete this.#entries[key];
  }
}

export class BusyKeys {
  #keys = $state<Record<string, true>>({});

  has(key: string): boolean {
    return !!this.#keys[key];
  }

  /** Run `fn` with `key` marked busy; a call while `key` is already busy is ignored. */
  async run<T>(key: string, fn: () => Promise<T>): Promise<T | undefined> {
    if (this.#keys[key]) return undefined;
    this.#keys[key] = true;
    try {
      return await fn();
    } finally {
      delete this.#keys[key];
    }
  }
}
