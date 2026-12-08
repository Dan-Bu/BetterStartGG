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

/**
 * TO dashboard: every playable set of the selected events in four columns
 * (ready → called → playing → done) with one-tap actions, plus the outbox
 * (what still has to reach start.gg, conflicts) and the audit log.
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
  protected readonly eventFilter = signal<string>('');
  protected readonly reporting = signal<string | null>(null);
  protected readonly busy = signal<string | null>(null);
  protected readonly error = signal('');
  protected readonly tab = signal<'outbox' | 'stations' | 'audit'>('outbox');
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

  /** Group labels only help when there is more than one group. */
  protected readonly showGroup = computed(() => this.groups().length > 1);

  private readonly openByKey = computed(() => {
    const m = new Map<string, OutboxItem>();
    // Items come newest first: keep the newest per set.
    for (const it of this.live.outbox()?.items ?? []) {
      const k = `${it.groupId}|${it.identifier}`;
      if (OPEN.has(it.status) && !m.has(k)) m.set(k, it);
    }
    return m;
  });

  private readonly rows = computed<Row[]>(() => {
    const open = this.openByKey();
    const ev = this.eventFilter();
    const q = this.query().trim().toLowerCase();
    const rows: Row[] = [];
    for (const g of this.groups()) {
      if (ev && g.eventId !== ev) continue;
      for (const s of this.live.setsOf(g.groupId)) {
        if (isByeSet(s)) continue;
        const names = (s.slots ?? []).map((sl) => sl.entrant?.name ?? '').filter(Boolean);
        if (q && !names.some((n) => n.toLowerCase().includes(q)) && (s.identifier ?? '').toLowerCase() !== q) continue;
        const key = `${g.groupId}|${s.identifier ?? s.id}`;
        rows.push({ key, set: s, group: g, names, open: open.get(key) });
      }
    }
    return rows;
  });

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
    ready.sort((a, b) => Number(!!a.busyNames) - Number(!!b.busyNames) || byCallOrder(a, b));
    called.sort(byCallOrder);
    playing.sort((a, b) => (a.set.startedAt ?? 0) - (b.set.startedAt ?? 0));
    done.sort((a, b) => (b.set.completedAt ?? 0) - (a.set.completedAt ?? 0));
    return [
      { id: 'ready', title: 'Ready to call', rows: ready, note: waiting ? `${waiting} waiting for earlier results` : '' },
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
      this.stations().map((s) => ({ station: s.station, busy: !!s.set })),
      this.picked(),
    ),
  );

  protected assign(row: Row, stationId: string) {
    const st = this.stations().find((s) => s.station.id === stationId);
    if (st) void this.act(row, 'station', undefined, st.station);
  }

  /** Stations by number, with the called / running set on each. */
  protected readonly stations = computed(() => {
    const busy = new Map<string, Row>();
    for (const r of this.rows()) {
      const id = r.set.station?.id;
      if (id && (r.set.state === SetState.Called || r.set.state === SetState.InProgress)) busy.set(String(id), r);
    }
    return [...(this.live.snapshot()?.overview?.stations?.nodes ?? [])]
      .sort((a, b) => (a.number ?? 0) - (b.number ?? 0))
      .map((station) => ({ station, set: busy.get(String(station.id)) }));
  });

  protected dismissNotice(at: number) {
    this.live.notices.update((list) => list.filter((n) => n.at !== at));
  }

  protected async addStation() {
    const next = Math.max(0, ...this.stations().map((s) => s.station.number ?? 0)) + 1;
    this.stationBusy.set(true);
    const err = await this.session.post('/api/stations', { number: next });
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
      this.error.set('Cannot reach the BetterStartGG laptop.');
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
