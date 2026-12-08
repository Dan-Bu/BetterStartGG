import { Injectable, computed, signal } from '@angular/core';
import { ActionRequest, Me } from './models';

/** Login state of this device and calls that need it. */
@Injectable({ providedIn: 'root' })
export class SessionService {
  readonly me = signal<Me | null>(null);
  readonly isTO = computed(() => !!this.me()?.isTO);

  constructor() {
    void this.refresh();
  }

  async refresh() {
    try {
      const res = await fetch('/api/me');
      if (res.ok) this.me.set(await res.json());
    } catch {
      /* server unreachable; banner shows it */
    }
  }

  /** start.gg login; comes back to `next` (default: the current page). */
  login(role: 'to' | 'player', next = location.pathname + location.search) {
    location.href = `/auth/login?role=${role}&next=${encodeURIComponent(next)}`;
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
      return { error: 'Cannot reach the BetterStartGG laptop.' };
    }
  }
}
