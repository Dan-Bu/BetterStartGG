import { Injectable, computed, signal } from '@angular/core';
import { EventInfo, OutboxSnapshot, SetData, SetsEvent, SyncStatus, TournamentSnapshot } from './models';

/**
 * Live connection to the BetterStartGG server. Holds tournament structure,
 * sync status and the sets of every bracket group any view asked for, kept
 * current through the server's event stream (SSE).
 */
@Injectable({ providedIn: 'root' })
export class LiveService {
  readonly connected = signal(false);
  readonly status = signal<SyncStatus | null>(null);
  readonly snapshot = signal<TournamentSnapshot | null>(null);
  /** Queued start.gg actions (pending, conflicts, recent). */
  readonly outbox = signal<OutboxSnapshot | null>(null);

  /** groupId → identifier → set */
  private readonly groups = signal<Record<string, Record<string, SetData>>>({});
  private readonly loaded = new Set<string>();
  private source?: EventSource;

  /** Events the TO selected for this venue. */
  readonly events = computed<EventInfo[]>(() => {
    const snap = this.snapshot();
    const selected = new Set(snap?.config.eventIds ?? []);
    return (snap?.overview?.events ?? []).filter((e) => selected.has(e.id));
  });

  constructor() {
    this.connect();
  }

  /** Sets of a phase group; reactive when read inside computed()/templates. Loads the group on first use. */
  setsOf(groupId: string): SetData[] {
    this.ensureGroup(groupId);
    return Object.values(this.groups()[groupId] ?? {});
  }

  event(eventId: string) {
    return computed(() => this.events().find((e) => e.id === eventId) ?? null);
  }

  private connect() {
    if (typeof EventSource === 'undefined') return; // tests / very old browsers
    const es = new EventSource('/api/stream');
    this.source = es;
    es.addEventListener('open', () => {
      const wasDisconnected = !this.connected();
      this.connected.set(true);
      // After a reconnect, refetch so nothing missed while away is lost.
      if (wasDisconnected) for (const g of this.loaded) void this.fetchGroup(g);
    });
    es.addEventListener('error', () => this.connected.set(false));
    es.addEventListener('status', (e) => this.status.set(JSON.parse((e as MessageEvent).data)));
    es.addEventListener('tournament', (e) => this.snapshot.set(JSON.parse((e as MessageEvent).data)));
    es.addEventListener('sets', (e) => this.merge(JSON.parse((e as MessageEvent).data)));
    es.addEventListener('outbox', (e) => this.outbox.set(JSON.parse((e as MessageEvent).data)));
  }

  private ensureGroup(groupId: string) {
    if (this.loaded.has(groupId)) return;
    this.loaded.add(groupId);
    void this.fetchGroup(groupId);
  }

  private async fetchGroup(groupId: string) {
    try {
      const res = await fetch(`/api/groups/${encodeURIComponent(groupId)}/sets`);
      if (res.ok) this.merge(await res.json(), true);
    } catch {
      /* offline from the server; SSE reconnect will refetch */
    }
  }

  private merge(ev: SetsEvent, replace = false) {
    this.groups.update((all) => {
      const current = replace ? {} : { ...(all[ev.groupId] ?? {}) };
      for (const s of ev.sets ?? []) current[s.identifier ?? s.id] = s;
      return { ...all, [ev.groupId]: current };
    });
  }
}
