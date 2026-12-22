import { Injectable, computed, signal } from '@angular/core';
import { ActionRequest, Me } from './models';

interface StartedLogin {
  role: 'to' | 'player';
  next: string;
  at: number;
}

const LOGIN_KEY = 'callout.login';

function readStarted(): StartedLogin | null {
  try {
    return JSON.parse(localStorage.getItem(LOGIN_KEY) ?? 'null') as StartedLogin | null;
  } catch {
    return null;
  }
}

/** Login state of this device and calls that need it. */
@Injectable({ providedIn: 'root' })
export class SessionService {
  readonly me = signal<Me | null>(null);
  readonly isTO = computed(() => !!this.me()?.isTO);

  /**
   * A login this device started and that has not come back yet. start.gg
   * loses the way back when it first has to log the player in on its own
   * site; the second try then goes straight through.
   */
  private readonly started = signal<StartedLogin | null>(readStarted());
  readonly loginUnfinished = computed(() => {
    const s = this.started();
    const me = this.me();
    return !!s && !!me && !me.loggedIn && Date.now() - s.at < 15 * 60_000;
  });

  constructor() {
    void this.refresh();
    // Back from start.gg in this tab, or the phone woke up: look again
    // (also which entrants I am: the TO may have changed the event).
    if (typeof document !== 'undefined') {
      let hiddenAt = 0;
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'hidden') hiddenAt = Date.now();
        else if (this.started() || Date.now() - hiddenAt > 10_000) void this.refresh();
      });
    }
  }

  async refresh() {
    try {
      const res = await fetch('/api/me', { cache: 'no-store' });
      if (res.ok) {
        const me = (await res.json()) as Me;
        this.me.set(me);
        if (me.loggedIn) this.forgetLogin();
      }
    } catch {
      /* server unreachable; banner shows it */
    }
  }

  /** start.gg login; comes back to `next` (default: the current page). */
  login(role: 'to' | 'player', next = location.pathname + location.search) {
    const s: StartedLogin = { role, next, at: Date.now() };
    try {
      localStorage.setItem(LOGIN_KEY, JSON.stringify(s));
    } catch {
      /* private mode: no retry hint */
    }
    this.started.set(s);
    location.href = `/auth/login?role=${role}&next=${encodeURIComponent(next)}`;
  }

  /** Second try of an unfinished login, to the same place. */
  retryLogin() {
    const s = this.started();
    if (s) this.login(s.role, s.next);
  }

  forgetLogin() {
    try {
      localStorage.removeItem(LOGIN_KEY);
    } catch {
      /* ignore */
    }
    this.started.set(null);
  }

  async logout() {
    await fetch('/auth/logout', { method: 'POST' });
    await this.refresh();
  }

  /** Queues a start.gg action. Resolves to an error message, or '' on success. */
  act(req: ActionRequest): Promise<string> {
    return this.post('/api/actions', req);
  }

  /** Settles a conflict: keep ours (overwrite start.gg) or take start.gg's result. */
  resolve(id: number, keep: boolean): Promise<string> {
    return this.post(`/api/outbox/${id}/resolve`, { keep });
  }

  post(url: string, body: unknown): Promise<string> {
    return this.send('POST', url, body);
  }

  /** Sends JSON. Resolves to an error message, or '' on success. */
  async send(method: 'POST' | 'PUT' | 'DELETE', url: string, body: unknown = {}): Promise<string> {
    return (await this.request(method, url, body)).error;
  }

  /** Sends JSON and returns the reply body, or an error message. */
  async request<T>(method: 'POST' | 'PUT' | 'DELETE', url: string, body: unknown = {}): Promise<{ data?: T; error: string }> {
    try {
      const res = await fetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      const data = await res.json().catch(() => undefined);
      if (res.ok) return { data: data as T, error: '' };
      if (res.status === 401) void this.refresh();
      return { error: data?.error ?? `Error ${res.status}` };
    } catch {
      return { error: 'Cannot reach the Callout laptop.' };
    }
  }
}
