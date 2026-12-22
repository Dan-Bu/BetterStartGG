import { Injectable, computed, signal } from '@angular/core';
import {
  EventInfo,
  LadderState,
  OutboxSnapshot,
  SetData,
  SetsEvent,
  SyncStatus,
  TournamentSnapshot,
  TunnelStatus,
  SetClaim,
  ScheduleState,
} from './models';

/**
 * Live connection to the Callout server. Holds tournament structure,
 * sync status, the ladder and the sets of every bracket group any view asked
 * for, kept current through the server's event stream (SSE) on the venue
 * network, or by long-polling /api/updates through the internet tunnel
 * (https), which does not pass SSE.
 */
@Injectable({ providedIn: 'root' })
export class LiveService {
  readonly connected = signal(false);
  readonly status = signal<SyncStatus | null>(null);
  readonly snapshot = signal<TournamentSnapshot | null>(null);
  /** Queued start.gg actions (pending, conflicts, recent). */
  readonly outbox = signal<OutboxSnapshot | null>(null);
  /** Short notes for TOs, e.g. "Dragon registered" (newest last). */
  readonly notices = signal<{ at: number; text: string }[]>([]);
  readonly ladder = signal<LadderState | null>(null);
  /** Server clock minus this device's clock (ms), for countdowns. */
  readonly clockOffset = signal(0);
  readonly tunnel = signal<TunnelStatus | null>(null);
  /** Player bracket reports waiting for the opponent or a TO. */
  readonly claims = signal<SetClaim[]>([]);
  /** Call order, stations per event, automatic mode. */
  readonly schedule = signal<ScheduleState | null>(null);

  /** groupId → identifier → set */
  /** The open claim for a set, if any. */
  claimFor(groupId: string, identifier: string | null | undefined): SetClaim | undefined {
    return this.claims().find((c) => c.groupId === groupId && c.identifier === identifier);
  }

  private readonly groups = signal<Record<string, Record<string, SetData>>>({});
  private readonly loaded = new Set<string>();
  private source?: EventSource;
  /** Last time the server was heard from (events and its 25 s ping). */
  private lastSeen = Date.now();
  private hiddenAt = 0;

  /** Events the TO selected for this venue. */
  readonly events = computed<EventInfo[]>(() => {
    const snap = this.snapshot();
    const selected = new Set(snap?.config.eventIds ?? []);
    return (snap?.overview?.events ?? []).filter((e) => selected.has(e.id));
  });

  constructor() {
    this.connect();
    if (typeof document === 'undefined') return;
    // Phones asleep or in the background often keep a dead connection
    // without any error: nothing new arrives until a reload. Notice that and
    // catch up.
    setInterval(() => {
      if (this.source && Date.now() - this.lastSeen > 60_000) this.reconnect();
    }, 15_000);
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') this.hiddenAt = Date.now();
      else if (this.hiddenAt && Date.now() - this.hiddenAt > 10_000) this.resync();
    });
    window.addEventListener('online', () => this.resync());
  }

  /** Back from the background or offline: reconnect and refetch what is shown. */
  private resync() {
    if (this.source) this.reconnect();
    else for (const g of this.loaded) void this.fetchGroup(g);
  }

  private reconnect() {
    this.source?.close();
    this.source = undefined;
    this.connected.set(false); // the next "open" refetches every loaded group
    this.lastSeen = Date.now();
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

  /** Server time now (ms). */
  serverNow() {
    return Date.now() + this.clockOffset();
  }

  private connect() {
    if (typeof location !== 'undefined' && location.protocol === 'https:') {
      void this.poll();
      return;
    }
    if (typeof EventSource === 'undefined') return; // tests / very old browsers
    const es = new EventSource('/api/stream');
    this.source = es;
    es.addEventListener('open', () => {
      this.lastSeen = Date.now();
      const wasDisconnected = !this.connected();
      this.connected.set(true);
      // After a reconnect, refetch so nothing missed while away is lost.
      if (wasDisconnected) for (const g of this.loaded) void this.fetchGroup(g);
    });
    es.addEventListener('error', () => this.connected.set(false));
    es.addEventListener('ping', () => (this.lastSeen = Date.now()));
    for (const type of ['status', 'tournament', 'sets', 'outbox', 'claims', 'notice', 'ladder', 'tunnel', 'schedule']) {
      es.addEventListener(type, (e) => {
        this.lastSeen = Date.now();
        this.handle(type, JSON.parse((e as MessageEvent).data));
      });
    }
  }

  /** Long-polling: asks for everything after the last event it saw. */
  private async poll() {
    let seq: number | null = null;
    let failures = 0;
    for (;;) {
      const started = Date.now();
      try {
        // The server holds a request up to 25 s; one that hangs longer died
        // while the phone slept.
        const ctl = new AbortController();
        const timer = setTimeout(() => ctl.abort(), 40_000);
        const res = await fetch(seq == null ? '/api/updates' : `/api/updates?since=${seq}`, {
          cache: 'no-store',
          signal: ctl.signal,
        }).finally(() => clearTimeout(timer));
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const body = (await res.json()) as { seq: number; reset: boolean; events: { type: string; data: unknown }[] };
        const wasDisconnected = !this.connected();
        this.connected.set(true);
        failures = 0;
        if (wasDisconnected || body.reset) for (const g of this.loaded) void this.fetchGroup(g);
        for (const e of body.events) this.handle(e.type, e.data);
        seq = body.seq;
        // The server answers at once when it is busy: don't hammer it.
        if (!body.events.length && Date.now() - started < 1000) await sleep(3000);
      } catch {
        this.connected.set(false);
        failures++;
        await sleep(Math.min(10_000, 1000 * 2 ** failures));
      }
    }
  }

  private handle(type: string, data: unknown) {
    switch (type) {
      case 'status':
        this.status.set(data as SyncStatus);
        break;
      case 'tournament':
        this.snapshot.set(data as TournamentSnapshot);
        break;
      case 'sets':
        this.merge(data as SetsEvent);
        break;
      case 'outbox':
        this.outbox.set(data as OutboxSnapshot);
        break;
      case 'ladder': {
        const l = data as LadderState;
        this.clockOffset.set(l.now - Date.now());
        this.ladder.set(l);
        break;
      }
      case 'tunnel':
        this.tunnel.set(data as TunnelStatus);
        break;
      case 'claims':
        this.claims.set((data as SetClaim[]) ?? []);
        break;
      case 'schedule':
        this.schedule.set(data as ScheduleState);
        break;
      case 'notice': {
        const n = data as { text: string };
        this.notices.update((list) => [...list.slice(-4), { at: Date.now(), text: n.text }]);
        break;
      }
    }
  }

  private ensureGroup(groupId: string) {
    if (this.loaded.has(groupId)) return;
    this.loaded.add(groupId);
    void this.fetchGroup(groupId);
  }

  private async fetchGroup(groupId: string) {
    try {
      const res = await fetch(`/api/groups/${encodeURIComponent(groupId)}/sets`, { cache: 'no-store' });
      if (res.ok) this.merge(await res.json(), true);
    } catch {
      /* offline from the server; SSE reconnect will refetch */
    }
  }

  private merge(ev: SetsEvent, replace = false) {
    this.groups.update((all) => {
      const current = replace ? {} : { ...(all[ev.groupId] ?? {}) };
      for (const s of ev.sets ?? []) current[s.identifier ?? s.id] = s;
      for (const ident of ev.removed ?? []) delete current[ident];
      return { ...all, [ev.groupId]: current };
    });
  }
}

function sleep(ms: number) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
