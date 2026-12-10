import { Component, computed, inject, input, output, signal } from '@angular/core';
import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { DEFAULT_LADDER_POINTS, LADDER_MODES, LadderMatch, LadderMode, LadderSeason, LadderView } from '../../core/models';
import { scoreOptions } from './alert';

interface Draft {
  name: string;
  game: string;
  mode: LadderMode;
  bestOf: number;
  points: string;
  participation: number;
  /** Season to book events into (season_events); 'new' adds one named newSeason. */
  season: number | 'new' | null;
  newSeason: string;
}

const emptyDraft = (): Draft => ({
  name: '',
  game: '',
  mode: 'season',
  bestOf: 5,
  points: DEFAULT_LADDER_POINTS.join(', '),
  participation: 1,
  season: null,
  newSeason: '',
});

/** Create or edit one ladder's settings. */
@Component({
  selector: 'app-ladder-editor',
  imports: [FormsModule],
  template: `
    <form (ngSubmit)="save()" class="grid">
      <label>Name <input name="name" [(ngModel)]="d.name" required maxlength="80" placeholder="SF6 Ladder" /></label>
      <label>
        Game
        <input name="game" [(ngModel)]="d.game" list="ladder-games" placeholder="Street Fighter 6" />
      </label>
      <label>
        Mode
        <select name="mode" [(ngModel)]="d.mode" (ngModelChange)="modeChanged()">
          @for (m of modes; track m.mode) {
            <option [value]="m.mode">{{ m.label }}</option>
          }
        </select>
      </label>
      <label>
        Matches
        <select name="bestOf" [(ngModel)]="d.bestOf">
          @for (n of [1, 3, 5, 7, 9]; track n) {
            <option [ngValue]="n">Best of {{ n }}</option>
          }
        </select>
      </label>
      @if (d.mode === 'season_events') {
        <label>
          Season
          <select name="season" [(ngModel)]="d.season" required>
            <option [ngValue]="null" disabled>Pick a season…</option>
            @for (x of seasons(); track x.id) {
              <option [ngValue]="x.id">{{ x.name }} ({{ x.events }} {{ x.events === 1 ? 'event' : 'events' }})</option>
            }
            <option ngValue="new">+ New season…</option>
          </select>
        </label>
        @if (d.season === 'new') {
          <label>
            Name of the new season
            <input name="newSeason" [(ngModel)]="d.newSeason" maxlength="60" placeholder="Winter 2026/27" required />
          </label>
        }
        <label class="wide">
          Points per place (1st, 2nd, …)
          <input name="points" [(ngModel)]="d.points" placeholder="20, 16, 13, 11, …" />
        </label>
        <label>
          Points for everyone else who played
          <input name="participation" type="number" min="0" [(ngModel)]="d.participation" />
        </label>
      }
      <p class="muted small wide">{{ hint() }}</p>
      <div class="wide">
        <button type="submit" [disabled]="busy()">{{ ladder() ? 'Save' : 'Create ladder' }}</button>
        @if (error()) {
          <span class="error">{{ error() }}</span>
        }
      </div>
    </form>
  `,
  styles: `
    .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(13rem, 1fr)); gap: .6rem 1rem; }
    label { display: flex; flex-direction: column; gap: .3rem; font-size: .85rem; font-weight: 600; color: var(--muted); }
    label input, label select { font-size: .95rem; font-weight: 400; color: var(--text); }
    .wide { grid-column: 1 / -1; }
    .small { font-size: .85rem; margin: 0; }
    .error { margin-left: .8rem; }
  `,
})
export class LadderEditor {
  private readonly session = inject(SessionService);
  private readonly live = inject(LiveService);
  /** Seasons to book into, newest first. */
  protected readonly seasons = computed(() => this.live.ladder()?.seasons ?? []);
  readonly ladder = input<LadderView | null>(null);
  readonly saved = output<void>();
  protected readonly modes = LADDER_MODES;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected d: Draft = emptyDraft();

  ngOnInit() {
    const l = this.ladder();
    if (l) {
      this.d = {
        name: l.name,
        game: l.game,
        mode: l.mode,
        bestOf: l.bestOf,
        points: l.points.join(', '),
        participation: l.participation,
        season: l.seasonId ?? null,
        newSeason: '',
      };
    }
  }

  /** Switching to season_events: preselect the newest season, or offer a new one. */
  protected modeChanged() {
    if (this.d.mode === 'season_events' && this.d.season === null) {
      this.d.season = this.seasons()[0]?.id ?? 'new';
    }
  }

  protected hint() {
    return this.modes.find((m) => m.mode === this.d.mode)?.hint ?? '';
  }

  protected async save() {
    const points = this.d.points.trim()
      ? this.d.points.split(/[\s,;]+/).filter(Boolean).map(Number)
      : undefined;
    if (points?.some((p) => !Number.isInteger(p) || p < 0)) {
      this.error.set('Points must be whole numbers, separated by commas.');
      return;
    }
    if (this.d.mode === 'season_events' && (this.d.season === null || (this.d.season === 'new' && !this.d.newSeason.trim()))) {
      this.error.set(this.d.season === 'new' ? 'Name the new season.' : 'Pick the season these events count for.');
      return;
    }
    this.busy.set(true);
    this.error.set('');
    let seasonId: number | undefined;
    if (this.d.mode === 'season_events') {
      if (this.d.season === 'new') {
        const res = await this.session.request<LadderSeason>('POST', '/api/ladder-seasons', { name: this.d.newSeason });
        if (!res.data) {
          this.busy.set(false);
          this.error.set(res.error);
          return;
        }
        this.d.season = res.data.id;
        this.d.newSeason = '';
      }
      seasonId = this.d.season as number;
    }
    const body = {
      name: this.d.name,
      game: this.d.game,
      mode: this.d.mode,
      bestOf: this.d.bestOf,
      points,
      participation: this.d.participation,
      seasonId,
    };
    const l = this.ladder();
    const err = l
      ? await this.session.send('PUT', `/api/ladders/${l.id}`, body)
      : await this.session.post('/api/ladders', body);
    this.busy.set(false);
    if (err) {
      this.error.set(err);
      return;
    }
    if (!l) this.d = emptyDraft();
    this.saved.emit();
  }
}

/**
 * TO page for ladders: create them, open or close the queue, settle
 * disputed results, award event points and end seasons.
 */
@Component({
  selector: 'app-ladder-manage',
  imports: [FormsModule, DatePipe, NgTemplateOutlet, RouterLink, LadderEditor],
  template: `
    <h1>Ladders</h1>
    @if (!session.isTO()) {
      <p class="muted">Only the TO can manage ladders. <a routerLink="/ladder">Back to the ladder</a></p>
    } @else {
      <datalist id="ladder-games">
        @for (g of games(); track g) {
          <option [value]="g"></option>
        }
      </datalist>
      <p><a routerLink="/ladders">Overview: running matches and leaderboards</a></p>

      @if (error()) {
        <p class="error" role="alert">{{ error() }}</p>
      }

      @if (attention().length) {
        <section class="panel warn">
          <h2>Needs you</h2>
          @for (m of attention(); track m.id) {
            <ng-container *ngTemplateOutlet="matchRow; context: { m: m }" />
          }
        </section>
      }

      @for (l of ladders(); track l.id) {
        <section class="panel">
          <header>
            <h2>{{ l.name }}</h2>
            <span class="muted">{{ modeLabel(l.mode) }} · best of {{ l.bestOf }} · {{ seasonLabel(l) }}</span>
            <button type="button" class="toggle" [class.on]="l.open" [disabled]="busy()" (click)="setOpen(l, !l.open)">
              {{ l.open ? 'Queue open' : 'Queue closed' }}
            </button>
          </header>

          <p class="small">
            {{ l.queue.length }} in queue{{ l.queue.length ? ': ' + tags(l) : '' }} ·
            {{ active(l).length }} playing ·
            {{ ranked(l) }} ranked{{ l.mode !== 'season' && l.eventName ? ' at ' + l.eventName : '' }}
          </p>

          @if (active(l).length) {
            @for (m of active(l); track m.id) {
              <ng-container *ngTemplateOutlet="matchRow; context: { m: m }" />
            }
          }

          <div class="actions">
            @if (l.mode === 'season_events') {
              <button type="button" [disabled]="busy() || !ranked(l) || !l.seasonId" (click)="finishEvent(l)">
                {{ awardLabel(l) }}
              </button>
              @if (l.eventFinished) {
                @if (l.bookedSeason === l.seasonId) {
                  <span class="ok small">Points booked into {{ l.seasonName }}</span>
                } @else {
                  <span class="warn small">Booked into {{ seasonName(l.bookedSeason) }}; award again to move it to {{ l.seasonName }}</span>
                }
              }
            }
            @if (l.mode === 'season') {
              <button type="button" class="ghost" [disabled]="busy()" (click)="endSeason(l)">End season {{ l.season }}</button>
            }
            <button type="button" class="ghost" [disabled]="busy()" (click)="edit.set(edit() === l.id ? null : l.id)">Settings</button>
            <button type="button" class="ghost danger" [disabled]="busy()" (click)="reset(l)">Reset ladder</button>
            <button type="button" class="ghost" [disabled]="busy()" (click)="archive(l)">Remove</button>
          </div>
          @if (edit() === l.id) {
            <app-ladder-editor [ladder]="l" (saved)="edit.set(null)" />
          }
        </section>
      }

      <section class="panel">
        <h2>New ladder</h2>
        <app-ladder-editor />
      </section>

      @if (recent().length) {
        <h2>Recent results</h2>
        @for (m of recent(); track m.id) {
          <div class="line" [class.voided]="m.state === 'voided'">
            <span class="res">
              {{ m.players[0].tag }} {{ m.state === 'cancelled' ? 'vs' : m.score[0] + '–' + m.score[1] }} {{ m.players[1].tag }}
              @if (m.state === 'done') {
                <span class="muted small">±{{ m.delta }}</span>
              }
            </span>
            <span class="muted small">
              {{ ladderName(m) }} · {{ m.finishedAt | date: 'shortTime' }}{{ m.note ? ' · ' + m.note : '' }}
              @if (m.state === 'done') {
                <button type="button" class="ghost undo" [disabled]="busy()" (click)="undo(m)">Undo</button>
              }
            </span>
          </div>
        }
      }
    }

    <ng-template #matchRow let-m="m">
      <div class="match">
        <span>
          <strong>{{ m.players[0].tag }}</strong> vs <strong>{{ m.players[1].tag }}</strong>
          <span class="muted small">· {{ ladderName(m) }} · {{ stateText(m) }}</span>
        </span>
        @if (m.state !== 'accept') {
          <select [(ngModel)]="pick[m.id]" [name]="'score' + m.id">
            <option [ngValue]="undefined">Score…</option>
            @for (o of options(m); track o.label) {
              <option [ngValue]="o.label">{{ m.players[0].tag }} {{ o.label }}</option>
            }
          </select>
          <button type="button" [disabled]="busy() || !pick[m.id]" (click)="resolve(m)">Set result</button>
        }
        <button type="button" class="ghost" [disabled]="busy()" (click)="cancel(m)">Cancel match</button>
      </div>
    </ng-template>
  `,
  styles: `
    .panel { background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); padding: 1.15rem 1.35rem;
             margin-bottom: 1rem; box-shadow: var(--shadow); }
    .panel.warn { border-color: rgb(255 181 71 / .5); background-image: linear-gradient(180deg, rgb(255 181 71 / .07), transparent 6rem); }
    header { display: flex; align-items: center; gap: .4rem .8rem; flex-wrap: wrap; margin-bottom: .2rem; }
    h2 { margin: 0; font-size: 1.15rem; }
    .toggle { margin-left: auto; background: var(--surface-2); border-color: var(--border); color: var(--muted); }
    .toggle::before { content: ''; width: .5rem; height: .5rem; border-radius: 50%; background: var(--faint); }
    .toggle:hover:not(:disabled) { background: #242938; border-color: var(--border-strong); color: var(--text); }
    .toggle.on, .toggle.on:hover:not(:disabled) { background: rgb(55 211 154 / .12); border-color: rgb(55 211 154 / .45); color: var(--ok); }
    .toggle.on::before { background: var(--ok); box-shadow: 0 0 8px var(--ok); }
    .actions { display: flex; gap: .5rem; flex-wrap: wrap; align-items: center; margin: .8rem 0 .2rem; }
    .match { display: flex; gap: .5rem; align-items: center; flex-wrap: wrap; padding: .5rem 0; border-top: 1px solid var(--border); }
    .match > span { flex: 1; min-width: 14rem; }
    .line { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: .3rem 1rem; padding: .4rem 0;
            border-top: 1px solid var(--border); }
    .line.voided .res { text-decoration: line-through; color: var(--muted); }
    .undo { margin-left: .5rem; min-height: 1.75rem; padding: .15rem .65rem; font-size: .8rem; }
  `,
})
export class LadderManage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly edit = signal<number | null>(null);
  protected pick: Record<number, string | undefined> = {};

  protected readonly ladders = computed(() => this.live.ladder()?.ladders ?? []);
  protected readonly recent = computed(() => this.live.ladder()?.recent ?? []);
  protected readonly attention = computed(() => (this.live.ladder()?.matches ?? []).filter((m) => m.state === 'disputed'));
  /** Game names of the selected events, for the game field. */
  protected readonly games = computed(() => [
    ...new Set(this.live.events().map((e) => e.videogame?.displayName).filter((g): g is string => !!g)),
  ]);

  protected active(l: LadderView) {
    return (this.live.ladder()?.matches ?? []).filter((m) => m.ladderId === l.id && m.state !== 'disputed');
  }

  protected tags(l: LadderView) {
    return l.queue.map((q) => q.tag).join(', ');
  }

  protected seasonName(id?: number) {
    return this.live.ladder()?.seasons.find((x) => x.id === id)?.name ?? 'another season';
  }

  protected seasonLabel(l: LadderView) {
    switch (l.mode) {
      case 'season':
        return `season ${l.season}`;
      case 'season_events':
        return l.seasonName ? `counts for ${l.seasonName}` : 'no season picked';
      default:
        return l.eventName ? `at ${l.eventName}` : 'this event';
    }
  }

  protected awardLabel(l: LadderView) {
    const ev = l.eventName || 'this event';
    if (!l.seasonId) return 'Pick a season in Settings first';
    const verb = l.eventFinished && l.bookedSeason === l.seasonId ? 'Update' : 'Award';
    return `${verb} points for ${ev} → ${l.seasonName}`;
  }

  protected modeLabel(m: LadderMode) {
    return LADDER_MODES.find((x) => x.mode === m)?.label ?? m;
  }

  protected ladderName(m: LadderMatch) {
    return this.ladders().find((l) => l.id === m.ladderId)?.name ?? 'Ladder';
  }

  protected stateText(m: LadderMatch) {
    switch (m.state) {
      case 'accept':
        return 'waiting for accept';
      case 'playing':
        return 'playing';
      case 'reported':
        return `reported ${m.score[0]}–${m.score[1]}, waiting for confirmation`;
      case 'disputed':
        return `reported ${m.score[0]}–${m.score[1]}, disputed`;
      default:
        return m.state;
    }
  }

  protected options(m: LadderMatch) {
    return scoreOptions(m.bestOf);
  }

  private async run(f: () => Promise<string>) {
    this.error.set('');
    this.busy.set(true);
    const err = await f();
    this.busy.set(false);
    if (err) this.error.set(err);
    return !err;
  }

  protected setOpen(l: LadderView, open: boolean) {
    return this.run(() => this.session.send('PUT', `/api/ladders/${l.id}`, { name: l.name, game: l.game, mode: l.mode, open }));
  }

  protected finishEvent(l: LadderView) {
    return this.run(() => this.session.post(`/api/ladders/${l.id}/finish-event`, {}));
  }

  protected endSeason(l: LadderView) {
    if (!confirm(`End season ${l.season} of ${l.name}? Ratings${l.mode === 'season_events' ? ' and points' : ''} start over; the old season stays stored.`)) return;
    return this.run(() => this.session.post(`/api/ladders/${l.id}/end-season`, {}));
  }

  /** Players with at least one counted match (newcomers have place 0). */
  protected ranked(l: LadderView) {
    return l.standings.filter((s) => s.place > 0).length;
  }

  protected reset(l: LadderView) {
    const what = l.mode === 'season' ? `season ${l.season}` : l.eventName || 'this event';
    const points = l.mode === 'season_events' && l.eventFinished ? ' Points already awarded stay until you award them again.' : '';
    if (!confirm(`Reset ${l.name} for ${what}? All its results stop counting and everyone goes back to 1500. Running matches are cancelled.${points}`)) return;
    return this.run(() => this.session.post(`/api/ladders/${l.id}/reset`, {}));
  }

  protected undo(m: LadderMatch) {
    if (!confirm(`Undo ${m.players[0].tag} ${m.score[0]}–${m.score[1]} ${m.players[1].tag}? Ratings are recalculated, including every match played after it.`)) return;
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/undo`, {}));
  }

  protected archive(l: LadderView) {
    if (!confirm(`Remove ${l.name}? Its results stay stored but it disappears from the list.`)) return;
    return this.run(() => this.session.send('DELETE', `/api/ladders/${l.id}`));
  }

  protected resolve(m: LadderMatch) {
    const o = this.options(m).find((x) => x.label === this.pick[m.id]);
    if (!o) return;
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/resolve`, { score: [o.mine, o.theirs] }));
  }

  protected cancel(m: LadderMatch) {
    if (!confirm(`Cancel ${m.players[0].tag} vs ${m.players[1].tag}? It won't count.`)) return;
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/resolve`, { cancel: true }));
  }
}
