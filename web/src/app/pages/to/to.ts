import { Component, ElementRef, computed, inject, signal, viewChild } from '@angular/core';
import { DatePipe } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { ActionKind, AuditEntry, OutboxItem, ReportPayload, SetData, SetState } from '../../core/models';
import { isByeSet } from '../../bracket/layout';
import { ReportForm } from './report-form';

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
}

const OPEN = new Set(['pending', 'conflict', 'failed']);

/**
 * TO dashboard: every playable set of the selected events in four columns
 * (ready → called → playing → done) with one-tap actions, plus the outbox
 * (what still has to reach start.gg, conflicts) and the audit log.
 */
@Component({
  selector: 'app-to',
  imports: [FormsModule, DatePipe, RouterLink, ReportForm],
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
  protected readonly tab = signal<'outbox' | 'audit'>('outbox');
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
    ready.sort(byCallOrder);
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
      case 'report': {
        const s = this.live.setsOf(it.groupId).find((x) => x.identifier === it.identifier);
        const w = s?.slots?.find((sl) => String(sl.entrant?.id) === String(it.payload.winnerId))?.entrant?.name;
        return it.payload.isDQ ? `DQ (${w ?? '?'} advances)` : `Report: ${w ?? '?'} wins`;
      }
    }
  }

  protected async act(row: Row, kind: ActionKind, report?: ReportPayload) {
    if (kind === 'reset' && !confirm(`Reset ${row.names.join(' vs ')}? Later sets that depend on it are reset too.`)) return;
    this.busy.set(row.key);
    this.error.set('');
    const err = await this.session.act({
      kind,
      groupId: row.group.groupId,
      identifier: row.set.identifier ?? row.set.id,
      report,
    });
    this.busy.set(null);
    if (err) this.error.set(err);
    else if (kind === 'report') this.reporting.set(null);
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
