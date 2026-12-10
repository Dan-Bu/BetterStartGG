import { Component, computed, inject, input, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { ActionKind, ReportPayload, SetData, SetState } from '../../core/models';
import { Bracket } from '../../bracket/bracket';
import { ReportForm } from '../../shared/report-form';
import { describeClaim } from '../../shared/claims';

/**
 * Loads one phase group's sets (live) and renders its bracket. With
 * seedEdit, a TO can drag first-round players onto each other to swap seeds.
 * With canReport, a TO clicks a set to report it (or reset a finished one).
 */
@Component({
  selector: 'app-group-view',
  imports: [Bracket, ReportForm],
  host: { '(document:keydown.escape)': 'close()' },
  template: `
    @if (seedEdit()) {
      <p class="hint" [class.error]="error()" role="status">
        {{ error() || (busy() ? 'Swapping seeds on start.gg…' : 'Seeding: drag a player onto another first-round player to swap them.') }}
      </p>
    } @else if (canReport() && !picked()) {
      <p class="hint" [class.error]="error()" role="status">{{ error() || 'Click a set to report it.' }}</p>
    }
    <app-bracket
      [sets]="sets()"
      [bracketType]="bracketType()"
      [seedEdit]="seedEdit() && !busy()"
      (seedSwap)="swap($event)"
      [pickable]="canReport()"
      (pick)="pick($event)"
    />
    @if (picked(); as s) {
      <div class="backdrop" (click)="close()"></div>
      <section class="panel" role="dialog" aria-label="Report set">
        <header>
          <strong>{{ names(s) }}</strong>
          <span class="muted">{{ s.fullRoundText }} · {{ s.identifier }}</span>
          <button type="button" class="x" (click)="close()" aria-label="Close">✕</button>
        </header>
        @if (pending()) {
          <p class="muted">Sending to start.gg…</p>
        }
        @if (claim(); as c) {
          <div class="claim" [class.bad]="c.state === 'disputed'">
            <p>
              {{ c.tag }} reported <strong>{{ describe(c, s) }}</strong>{{ c.state === 'disputed' ? '; ' + c.disputedBy + ' disagrees.' : ', waiting for the opponent.' }}
            </p>
            <div class="row">
              <button type="button" [disabled]="busy()" (click)="confirmClaim(s, true)">Confirm</button>
              <button type="button" class="ghost" [disabled]="busy()" (click)="confirmClaim(s, false)">Reject</button>
              <span class="muted small">Or report the right result below.</span>
            </div>
          </div>
        }
        @if (s.state === SetState.Completed) {
          <p>Finished{{ s.displayScore ? ': ' + s.displayScore : '' }}.</p>
          <div class="row">
            <button type="button" class="ghost" [disabled]="busy()" (click)="act(s, 'reset')">Reset set</button>
            <span class="muted small">To change the result, reset it, then report again. Later sets that depend on it are reset too.</span>
          </div>
        } @else {
          <app-report-form [set]="s" (report)="act(s, 'report', $event)" (cancel)="close()" />
        }
        @if (error()) {
          <p class="error" role="alert">{{ error() }}</p>
        }
      </section>
    }
  `,
  styles: `
    .hint { margin: 0 0 .75rem; font-size: .9rem; color: var(--muted); }
    .hint.error, .error { color: var(--bad); }
    .backdrop { position: fixed; inset: 0; background: rgb(5 6 10 / .6); backdrop-filter: blur(3px); z-index: 20; }
    .panel { position: fixed; z-index: 21; left: 50%; top: 50%; transform: translate(-50%, -50%);
             width: min(30rem, calc(100vw - 2rem)); background: var(--surface); border: 1px solid var(--border-strong);
             border-radius: var(--radius-lg); padding: 1.1rem 1.25rem 1.25rem; box-shadow: 0 24px 60px rgb(0 0 0 / .55); }
    header { display: flex; flex-wrap: wrap; gap: .25rem .75rem; align-items: baseline; margin-bottom: .6rem; }
    .x { margin-left: auto; min-height: 0; padding: .1rem .45rem; background: none; border: 0; color: var(--muted); font-size: 1.1rem; }
    .x:hover:not(:disabled) { background: var(--surface-2); color: var(--text); }
    .row { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; margin-bottom: .25rem; }
    .small { font-size: .8rem; }
    .claim { padding: .55rem .75rem; border-radius: var(--radius-sm); margin-bottom: .6rem; background: var(--accent-soft);
             border: 1px solid rgb(123 107 255 / .25); }
    .claim.bad { background: rgb(255 181 71 / .1); border-color: rgb(255 181 71 / .3); }
    .claim p { margin: 0 0 .4rem; }
  `,
})
export class GroupView {
  private readonly live = inject(LiveService);
  private readonly session = inject(SessionService);
  readonly groupId = input.required<string>();
  readonly bracketType = input<string | null>(null);
  readonly phaseId = input<string>('');
  readonly seedEdit = input(false);
  /** TO: click a set to report it. */
  readonly canReport = input(false);

  protected readonly SetState = SetState;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly sets = computed(() => this.live.setsOf(this.groupId()));
  /** Identifier of the clicked set; the set itself stays live. */
  private readonly pickedIdent = signal<string | null>(null);
  protected readonly picked = computed(() => {
    const id = this.pickedIdent();
    return id ? (this.sets().find((s) => (s.identifier ?? String(s.id)) === id) ?? null) : null;
  });
  /** An action for the picked set is still on its way to start.gg. */
  protected readonly pending = computed(() => {
    const id = this.pickedIdent();
    return (this.live.outbox()?.items ?? []).some(
      (it) => it.groupId === this.groupId() && it.identifier === id && it.status === 'pending',
    );
  });

  /** A player's report on the picked set, waiting for confirmation. */
  protected readonly claim = computed(() => {
    const id = this.pickedIdent();
    return id ? this.live.claimFor(this.groupId(), id) : undefined;
  });

  protected describe = describeClaim;

  protected async confirmClaim(s: SetData, ok: boolean) {
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.post('/api/claims/confirm', {
      groupId: this.groupId(),
      identifier: s.identifier ?? String(s.id),
      ok,
    });
    this.busy.set(false);
    if (err) this.error.set(err);
    else if (ok) this.close();
  }

  protected pick(s: SetData) {
    this.error.set('');
    this.pickedIdent.set(s.identifier ?? String(s.id));
  }

  protected close() {
    this.pickedIdent.set(null);
    this.error.set('');
  }

  protected names(s: SetData) {
    return (s.slots ?? []).map((sl) => sl.entrant?.name ?? '—').join(' vs ');
  }

  protected async act(s: SetData, kind: ActionKind, report?: ReportPayload) {
    if (kind === 'reset' && !confirm(`Reset ${this.names(s)}? Later sets that depend on it are reset too.`)) return;
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.act({ kind, groupId: this.groupId(), identifier: s.identifier ?? String(s.id), report });
    this.busy.set(false);
    if (err) this.error.set(err);
    else if (kind === 'report') this.close();
  }

  protected async swap(ev: { from: string; to: string }) {
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.post(`/api/phases/${encodeURIComponent(this.phaseId())}/swap`, {
      seed1: ev.from,
      seed2: ev.to,
    });
    this.busy.set(false);
    this.error.set(err);
  }
}
