import { Component, ElementRef, computed, inject, signal, viewChild } from '@angular/core';
import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { ActionKind, AuditEntry, OutboxItem, ReportPayload, SetClaim, SetData, SetState, StationInfo } from '../../core/models';
import { describeClaim } from '../../shared/claims';
import { isByeSet } from '../../bracket/layout';
import { ReportForm } from '../../shared/report-form';
import { planStations } from './plan';

interface GroupRef {
  groupId: string;
  eventId: string;
  eventName: string;
  label: string;
}

export interface Row {
  key: string;
  set: SetData;
  group: GroupRef;
  names: string[];
  /** Newest unfinished outbox action for this set. */
  open?: OutboxItem;
  /** Ready sets only: players already called or playing in another set. */
  busyNames?: string[];
}

const OPEN = new Set(['pending', 'conflict', 'failed']);

/** A station with the set on it and the event it belongs to ('' = shared). */
export interface StationRow {
  station: StationInfo;
  set?: Row;
  owner: string;
}

/**
 * TO dashboard, one tab per event: its playable sets in four columns
 * (ready → called → playing → done) with one-tap actions, its stations and
 * automatic mode; plus the outbox (what still has to reach start.gg,
 * conflicts) and the audit log.
 */
@Component({
  selector: 'app-to',
  imports: [FormsModule, DatePipe, NgTemplateOutlet, RouterLink, ReportForm],
  templateUrl: './to.html',
  styleUrl: './to.scss',
  host: { '(document:keydown)': 'onKey($event)' },
})
export class ToDashboard {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);

  protected readonly query = signal('');
  /** Event tab the TO picked (remembered on this device). */
  private readonly chosen = signal(localStorage.getItem('to.event') ?? '');
  /** The event shown: the chosen one while it is selected for the venue, else the first. */
  protected readonly eventId = computed(() => {
    const events = this.live.events();
    const c = this.chosen();
    return events.some((e) => e.id === c) ? c : (events[0]?.id ?? '');
  });
  protected readonly event = computed(() => this.live.events().find((e) => e.id === this.eventId()) ?? null);
  /** Automatic mode for the shown event. */
  protected readonly auto = computed(() => !!this.live.schedule()?.auto?.[this.eventId()]);
  protected readonly autoNote = computed(() => this.live.schedule()?.notes?.[this.eventId()] ?? '');
  protected readonly autoBusy = signal(false);
  protected readonly reporting = signal<string | null>(null);
  protected readonly busy = signal<string | null>(null);
  protected readonly error = signal('');
  protected readonly tab = signal<'outbox' | 'stations' | 'audit'>('stations');
  protected readonly stationBusy = signal(false);
  protected readonly audit = signal<AuditEntry[] | null>(null);
  private readonly search = viewChild<ElementRef<HTMLInputElement>>('search');

  /** Every phase group of the selected events. */
  private readonly groups = computed<GroupRef[]>(() => {
    const out: GroupRef[] = [];
    for (const e of this.live.events()) {
      const phases = [...(e.phases ?? [])].sort((a, b) => (a.phaseOrder ?? 0) - (b.phaseOrder ?? 0));
      for (const ph of phases) {
        const nodes = ph.phaseGroups?.nodes ?? [];
        for (const g of nodes) {
          const label = nodes.length > 1 ? `${ph.name} ${g.displayIdentifier ?? ''}` : (ph.name ?? '');
          out.push({ groupId: g.id, eventId: e.id, eventName: e.name ?? '', label: label.trim() });
        }
      }
    }
    return out;
  });

  /** Group labels only help when the shown event has more than one group. */
  protected readonly showGroup = computed(() => this.groups().filter((g) => g.eventId === this.eventId()).length > 1);

  private readonly openByKey = computed(() => {
    const m = new Map<string, OutboxItem>();
    // Items come newest first: keep the newest per set.
    for (const it of this.live.outbox()?.items ?? []) {
      const k = `${it.groupId}|${it.identifier}`;
      if (OPEN.has(it.status) && !m.has(k)) m.set(k, it);
    }
    return m;
  });

  /** Every set of every selected event. */
  private readonly allRows = computed<Row[]>(() => {
    const open = this.openByKey();
    const rows: Row[] = [];
    for (const g of this.groups()) {
      for (const s of this.live.setsOf(g.groupId)) {
        if (isByeSet(s)) continue;
        const names = (s.slots ?? []).map((sl) => sl.entrant?.name ?? '').filter(Boolean);
        const key = `${g.groupId}|${s.identifier ?? s.id}`;
        rows.push({ key, set: s, group: g, names, open: open.get(key) });
      }
    }
    return rows;
  });

  /** Sets on screen: the shown event's, or a search across all events. */
  private readonly rows = computed<Row[]>(() => {
    const ev = this.eventId();
    const q = this.query().trim().toLowerCase();
    return this.allRows().filter((r) => {
      if (q) return r.names.some((n) => n.toLowerCase().includes(q)) || (r.set.identifier ?? '').toLowerCase() === q;
      return !ev || r.group.eventId === ev;
    });
  });

  /** Searching shows sets of every event. */
  protected readonly searching = computed(() => !!this.query().trim());

  /** Per event tab: what is going on, and what needs the TO. */
  protected readonly tabStats = computed(() => {
    const stats = new Map<string, { ready: number; live: number; attention: number }>();
    const eventOf = new Map(this.groups().map((g) => [g.groupId, g.eventId]));
    for (const e of this.live.events()) stats.set(e.id, { ready: 0, live: 0, attention: 0 });
    for (const r of this.allRows()) {
      const s = stats.get(r.group.eventId);
      if (!s) continue;
      if (r.set.state === SetState.Called || r.set.state === SetState.InProgress) s.live++;
      else if (r.set.state !== SetState.Completed && r.names.length === 2) s.ready++;
      if (r.open && r.open.status !== 'pending') s.attention++;
    }
    for (const c of this.live.claims()) {
      const s = stats.get(eventOf.get(c.groupId) ?? '');
      if (s) s.attention++;
    }
    return stats;
  });

  protected pickEvent(id: string) {
    this.chosen.set(id);
    localStorage.setItem('to.event', id);
    this.picked.set(new Map());
    this.reporting.set(null);
  }

  protected async setAuto(on: boolean) {
    const id = this.eventId();
    if (!id) return;
    this.autoBusy.set(true);
    const err = await this.session.send('PUT', `/api/events/${encodeURIComponent(id)}/auto`, { on });
    this.autoBusy.set(false);
    if (err) this.error.set(err);
  }

  protected isHeld(row: Row) {
    return this.auto() && (this.live.schedule()?.held ?? []).includes(row.key);
  }

  /** Let automatic mode call a set the TO moved back to ready. */
  protected async release(row: Row) {
    const err = await this.session.send('POST', '/api/schedule/release', { key: row.key });
    if (err) this.error.set(err);
  }

  protected async setOwner(s: StationRow, eventId: string) {
    const err = await this.session.send('PUT', `/api/stations/${encodeURIComponent(s.station.id)}/event`, { eventId });
    if (err) this.error.set(err);
  }

  protected eventName(id: string) {
    return this.live.events().find((e) => e.id === id)?.name ?? '';
  }

  protected readonly columns = computed(() => {
    const ready: Row[] = [];
    const called: Row[] = [];
    const playing: Row[] = [];
    const done: Row[] = [];
    let waiting = 0;
    for (const r of this.rows()) {
      switch (r.set.state) {
        case SetState.Called:
          called.push(r);
          break;
        case SetState.InProgress:
          playing.push(r);
          break;
        case SetState.Completed:
          done.push(r);
          break;
        default:
          if (r.names.length === 2) ready.push(r);
          else waiting++;
      }
    }
    // Round robin and pools: a player can be ready in one set while still
    // playing another. Flag those sets and call free players first.
    const playingNow = new Set<string>();
    for (const r of [...called, ...playing]) {
      for (const sl of r.set.slots ?? []) if (sl.entrant) playingNow.add(String(sl.entrant.id));
    }
    for (const r of ready) {
      const b = (r.set.slots ?? []).filter((sl) => sl.entrant && playingNow.has(String(sl.entrant.id)));
      r.busyNames = b.length ? b.map((sl) => sl.entrant!.name ?? '?') : undefined;
    }
    // Best first, as the scheduler ranks them (critical path, waiting time).
    const rank = new Map<string, number>();
    for (const keys of Object.values(this.live.schedule()?.order ?? {})) keys.forEach((k, i) => rank.set(k, i));
    const pos = (r: Row) => rank.get(r.key) ?? Number.MAX_SAFE_INTEGER;
    ready.sort((a, b) => Number(!!a.busyNames) - Number(!!b.busyNames) || pos(a) - pos(b) || byCallOrder(a, b));
    called.sort(byCallOrder);
    playing.sort((a, b) => (a.set.startedAt ?? 0) - (b.set.startedAt ?? 0));
    done.sort((a, b) => (b.set.completedAt ?? 0) - (a.set.completedAt ?? 0));
    return [
      {
        id: 'ready',
        title: 'Ready to call',
        rows: ready,
        note: [this.auto() && ready.length ? 'Called automatically, top first' : '', waiting ? `${waiting} waiting for earlier results` : '']
          .filter(Boolean)
          .join(' · '),
      },
      { id: 'called', title: 'Called', rows: called, note: '' },
      { id: 'playing', title: 'Playing', rows: playing, note: '' },
      { id: 'done', title: 'Done', rows: done.slice(0, 15), note: done.length > 15 ? `${done.length - 15} older` : '' },
    ];
  });

  protected readonly outboxItems = computed(() => {
    const items = this.live.outbox()?.items ?? [];
    const rank: Record<string, number> = { conflict: 0, failed: 1, pending: 2 };
    return [...items].sort((a, b) => (rank[a.status] ?? 3) - (rank[b.status] ?? 3) || b.id - a.id);
  });

  /** Set label for outbox/audit lines. */
  protected describe(groupId: string, identifier: string): string {
    const g = this.groups().find((x) => x.groupId === groupId);
    const s = g ? this.live.setsOf(groupId).find((x) => x.identifier === identifier) : undefined;
    const names = (s?.slots ?? []).map((sl) => sl.entrant?.name).filter(Boolean).join(' vs ');
    return `${names || 'Set ' + identifier}${g ? ' · ' + g.eventName : ''}`;
  }

  protected kindLabel(it: OutboxItem): string {
    switch (it.kind) {
      case 'call':
        return 'Call';
      case 'start':
        return 'Start';
      case 'reset':
        return 'Reset';
      case 'uncall':
        return 'Back to ready';
      case 'unstart':
        return 'Back to called';
      case 'station':
        return `Station ${(it.payload as { number?: number }).number ?? '?'}`;
      case 'report': {
        const s = this.live.setsOf(it.groupId).find((x) => x.identifier === it.identifier);
        const w = s?.slots?.find((sl) => String(sl.entrant?.id) === String(it.payload.winnerId))?.entrant?.name;
        return it.payload.isDQ ? `DQ (${w ?? '?'} advances)` : `Report: ${w ?? '?'} wins`;
      }
    }
  }

  protected async act(row: Row, kind: ActionKind, report?: ReportPayload, station?: StationInfo) {
    if (kind === 'reset' && !confirm(`Reset ${row.names.join(' vs ')}? Later sets that depend on it are reset too.`)) return false;
    this.busy.set(row.key);
    this.error.set('');
    const err = await this.session.act({
      kind,
      groupId: row.group.groupId,
      identifier: row.set.identifier ?? row.set.id,
      report,
      station: station ? { stationId: station.id, number: station.number ?? 0 } : undefined,
    });
    this.busy.set(null);
    if (err) this.error.set(err);
    else if (kind === 'report') this.reporting.set(null);
    return !err;
  }

  protected claimOf(row: Row): SetClaim | undefined {
    return this.live.claimFor(row.group.groupId, row.set.identifier ?? String(row.set.id));
  }

  protected describeClaim(c: SetClaim, row: Row) {
    return describeClaim(c, row.set);
  }

  /** Confirm a player's report (sends it to start.gg) or reject it. */
  protected async confirmClaim(row: Row, ok: boolean) {
    this.busy.set(row.key);
    this.error.set('');
    const err = await this.session.post('/api/claims/confirm', {
      groupId: row.group.groupId,
      identifier: row.set.identifier ?? String(row.set.id),
      ok,
    });
    this.busy.set(null);
    if (err) this.error.set(err);
  }

  /**
   * Call (or start) a ready set and put it on its planned station, if any.
   * Without stations, sets are just called.
   */
  protected async go(row: Row, kind: 'call' | 'start') {
    const st = this.planned().get(row.key);
    if (!(await this.act(row, kind))) return;
    this.picked.update((m) => {
      const n = new Map(m);
      n.delete(row.key);
      return n;
    });
    if (st && String(row.set.station?.id ?? '') !== String(st.id)) await this.act(row, 'station', undefined, st);
  }

  protected sameId(a: unknown, b: unknown) {
    return a != null && b != null && String(a) === String(b);
  }

  /** The TO's own station choice for a ready set ('' = no station). */
  protected readonly picked = signal<ReadonlyMap<string, string>>(new Map());

  protected pick(row: Row, stationId: string) {
    this.picked.update((m) => new Map(m).set(row.key, stationId));
  }

  /** Station each ready set would be called to; follows stations as they free up. */
  protected readonly planned = computed(() =>
    planStations(
      this.columns()[0].rows.map((r) => ({ key: r.key, ownStation: r.set.station?.id })),
      this.stations().map((s) => ({ station: s.station, busy: !!s.set, rank: s.owner ? 0 : 1 })),
      this.picked(),
    ),
  );

  protected assign(row: Row, stationId: string) {
    const st = this.stations().find((s) => s.station.id === stationId);
    if (st) void this.act(row, 'station', undefined, st.station);
  }

  /** Every station by number, with the called / running set on it and its event. */
  protected readonly allStations = computed<StationRow[]>(() => {
    const busy = new Map<string, Row>();
    for (const r of this.allRows()) {
      const id = r.set.station?.id;
      if (id && (r.set.state === SetState.Called || r.set.state === SetState.InProgress)) busy.set(String(id), r);
    }
    const owners = this.live.schedule()?.stations ?? {};
    const selected = new Set(this.live.events().map((e) => e.id));
    return [...(this.live.snapshot()?.overview?.stations?.nodes ?? [])]
      .sort((a, b) => (a.number ?? 0) - (b.number ?? 0))
      .map((station) => {
        const owner = owners[String(station.id)] ?? '';
        return { station, set: busy.get(String(station.id)), owner: selected.has(owner) ? owner : '' };
      });
  });

  /** Stations the shown event may use: its own, then the shared ones. */
  protected readonly stations = computed<StationRow[]>(() => {
    const ev = this.eventId();
    const own = this.allStations().filter((s) => s.owner === ev);
    return [...own, ...this.allStations().filter((s) => !s.owner)];
  });

  protected readonly ownStations = computed(() => this.stations().filter((s) => s.owner));
  protected readonly sharedStations = computed(() => this.stations().filter((s) => !s.owner));

  protected dismissNotice(at: number) {
    this.live.notices.update((list) => list.filter((n) => n.at !== at));
  }

  protected async addStation() {
    const next = Math.max(0, ...this.allStations().map((s) => s.station.number ?? 0)) + 1;
    this.stationBusy.set(true);
    // With several events, a new station belongs to the one shown.
    const eventId = this.live.events().length > 1 ? this.eventId() : '';
    const err = await this.session.post('/api/stations', { number: next, eventId });
    this.stationBusy.set(false);
    if (err) this.error.set(err);
  }

  protected async removeStation(st: StationInfo) {
    if (!confirm(`Delete station ${st.number}?`)) return;
    this.stationBusy.set(true);
    try {
      const res = await fetch(`/api/stations/${encodeURIComponent(st.id)}`, { method: 'DELETE' });
      if (!res.ok) this.error.set((await res.json().catch(() => ({}))).error ?? `Error ${res.status}`);
    } catch {
      this.error.set('Cannot reach the Callout laptop.');
    } finally {
      this.stationBusy.set(false);
    }
  }

  protected async resolve(it: OutboxItem, keep: boolean) {
    const err = await this.session.resolve(it.id, keep);
    if (err) this.error.set(err);
  }

  protected async showAudit() {
    this.tab.set('audit');
    try {
      const res = await fetch('/api/audit');
      if (res.ok) this.audit.set(await res.json());
    } catch {
      /* ignore */
    }
  }

  protected score(s: SetData, i: number): string {
    const sl = s.slots?.[i];
    if (!sl?.entrant || s.state !== SetState.Completed) return '';
    const won = String(s.winnerId) === String(sl.entrant.id);
    if (s.displayScore === 'DQ') return won ? '✓' : 'DQ';
    const v = sl.standing?.stats?.score?.value;
    return v != null && v >= 0 ? String(v) : won ? 'W' : 'L';
  }

  protected isWinner(s: SetData, i: number) {
    const e = s.slots?.[i]?.entrant;
    return !!e && s.winnerId != null && String(s.winnerId) === String(e.id);
  }

  protected since(ts: number | null): string {
    if (!ts) return '';
    const m = Math.floor((Date.now() / 1000 - ts) / 60);
    return m < 1 ? 'just now' : `${m} min`;
  }

  protected onKey(e: KeyboardEvent) {
    const target = e.target as HTMLElement;
    const typing = target.tagName === 'INPUT' || target.tagName === 'TEXTAREA';
    if (e.key === '/' && !typing) {
      e.preventDefault();
      this.search()?.nativeElement.focus();
    } else if (e.key === 'Escape') {
      if (this.reporting()) this.reporting.set(null);
      else if (typing) (target as HTMLInputElement).blur();
    }
  }
}

/** Earlier rounds first; winners side before losers side in the same depth. */
function byCallOrder(a: Row, b: Row): number {
  const ra = a.set.round ?? 0;
  const rb = b.set.round ?? 0;
  const ia = a.set.identifier ?? '';
  const ib = b.set.identifier ?? '';
  // Identifiers run A…Z, AA…: shorter first.
  return Math.abs(ra) - Math.abs(rb) || rb - ra || ia.length - ib.length || ia.localeCompare(ib);
}
