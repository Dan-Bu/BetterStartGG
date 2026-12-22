import { Component, DestroyRef, computed, inject, input, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { SessionService } from '../../core/session.service';

interface Player {
  userId: string;
  slug: string;
  gamerTag: string;
  prefix?: string;
  count?: number;
  lastAt?: number;
}

/** start.gg's add-attendee page (not verified: admin pages need a login). */
const attendeesUrl = (tournamentSlug: string) => `https://www.start.gg/admin/${tournamentSlug}/attendees`;

/**
 * Adds a player to an event before it starts. start.gg cannot search users,
 * so the search covers everyone who played the TO's earlier tournaments; a
 * profile link works for anyone; players without an account go through
 * start.gg's own attendee page.
 */
@Component({
  selector: 'app-add-player',
  imports: [FormsModule],
  template: `
    @if (team()) {
      <h2>Add a team</h2>
      <p class="muted small">
        This is a team event. start.gg's API registers single players only, so teams sign up on start.gg (or you add
        them on its attendee page). They show up here within a minute (use "Reload seeds").
      </p>
      @if (tournamentSlug()) {
        <p><a [href]="attendees()" target="_blank" rel="noopener">Open start.gg's attendee page ↗</a></p>
      }
    } @else {
    <h2>Add a player</h2>
    <p class="muted small">
      Players can also register themselves on start.gg (My matches → Register here!); they show up here within a minute.
    </p>
    <div class="row">
      <input
        type="search"
        [ngModel]="query()"
        (ngModelChange)="search($event)"
        placeholder="Search players from your earlier tournaments"
        aria-label="Search known players"
      />
    </div>
    @if (building()) {
      <p class="muted small">Reading your earlier tournaments… results grow over the next minutes.</p>
    }
    @for (p of results(); track p.userId) {
      <div class="hit">
        <span><span class="muted">{{ p.prefix ? p.prefix + ' | ' : '' }}</span><strong>{{ p.gamerTag }}</strong></span>
        <span class="muted small">{{ p.count }} tournament{{ p.count === 1 ? '' : 's' }}</span>
        @if (isIn(p)) {
          <span class="in small">in the event</span>
        } @else {
          <button type="button" [disabled]="busy()" (click)="add(p)">Add</button>
        }
      </div>
    } @empty {
      @if (query().trim() && !building()) {
        <p class="muted small">No one called "{{ query() }}" in your earlier tournaments.</p>
      }
    }

    <details>
      <summary>Add by start.gg profile link</summary>
      <form class="row" (ngSubmit)="lookup()">
        <input name="profile" [(ngModel)]="profile" placeholder="https://www.start.gg/user/abc123" />
        <button type="submit" class="alt" [disabled]="busy() || !profile.trim()">Find</button>
      </form>
      @if (found(); as p) {
        <div class="hit">
          <span><span class="muted">{{ p.prefix ? p.prefix + ' | ' : '' }}</span><strong>{{ p.gamerTag || p.slug }}</strong></span>
          <button type="button" [disabled]="busy()" (click)="add(p)">Add</button>
        </div>
      }
      <p class="muted small">Players find their link in the start.gg app under Profile → Share.</p>
    </details>

    <details>
      <summary>Player without a start.gg account</summary>
      <p class="muted small">
        start.gg's API cannot add players by name only. Add them on start.gg's attendee page; they show up here within a
        minute (use "Reload seeds").
      </p>
      <form class="row" (ngSubmit)="anonymous()">
        <input name="anon" [(ngModel)]="anonName" placeholder="Name" />
        <button type="submit" class="alt" [disabled]="!anonName.trim()">Copy name and open start.gg</button>
      </form>
    </details>

    @if (message()) {
      <p [class.ok]="!failed()" [class.error]="failed()" role="status">{{ message() }}</p>
    }
    }
  `,
  styles: `
    :host { display: block; margin-top: 2rem; max-width: 40rem; }
    h2 { font-size: 1.1rem; }
    .small { font-size: .85rem; }
    .row { display: flex; gap: .5rem; margin: .4rem 0; }
    .row input { flex: 1; }
    .hit { display: flex; gap: .6rem; align-items: center; padding: .35rem 0; border-top: 1px solid var(--border); }
    .hit span:first-child { flex: 1; }
    .hit button { min-height: 1.9rem; padding: .25rem .8rem; font-size: .85rem; }
    details { margin-top: .8rem; }
    summary { color: var(--accent-hover); }
    .ok { color: var(--ok); }
    .in { color: var(--ok); min-width: 4.6rem; text-align: center; }
  `,
})
export class AddPlayer {
  private readonly session = inject(SessionService);
  readonly eventId = input.required<string>();
  readonly tournamentSlug = input('');
  /** Team event (doubles): the API cannot register teams. */
  readonly team = input(false);
  protected readonly attendees = computed(() => attendeesUrl(this.tournamentSlug()));
  /** Entrant names already in the event ("Prefix | Tag" or "Tag"). */
  readonly taken = input<string[]>([]);
  private readonly takenSet = computed(() => new Set(this.taken().map((n) => n.toLowerCase())));

  protected isIn(p: Player) {
    const t = this.takenSet();
    return t.has(p.gamerTag.toLowerCase()) || (!!p.prefix && t.has(`${p.prefix} | ${p.gamerTag}`.toLowerCase()));
  }
  /** A player was registered (start.gg shows them in the seeding shortly). */
  readonly added = output<string>();

  protected readonly query = signal('');
  protected readonly results = signal<Player[]>([]);
  protected readonly building = signal(false);
  protected readonly busy = signal(false);
  protected readonly message = signal('');
  protected readonly failed = signal(false);
  protected readonly found = signal<Player | null>(null);
  protected profile = '';
  protected anonName = '';
  private timer: ReturnType<typeof setTimeout> | undefined;
  private seq = 0;

  constructor() {
    inject(DestroyRef).onDestroy(() => clearTimeout(this.timer));
  }

  protected search(q: string) {
    this.query.set(q);
    clearTimeout(this.timer);
    if (!q.trim()) {
      this.results.set([]);
      return;
    }
    this.timer = setTimeout(() => void this.runSearch(q), 250);
  }

  private async runSearch(q: string) {
    const n = ++this.seq;
    try {
      const res = await fetch(`/api/players/search?q=${encodeURIComponent(q)}`);
      const body = await res.json();
      if (n !== this.seq) return; // a newer search is running
      if (!res.ok) {
        this.show(body.error ?? `Error ${res.status}`, true);
        return;
      }
      this.results.set(body.players ?? []);
      this.building.set(!!body.building);
      if (body.building) this.timer = setTimeout(() => void this.runSearch(this.query()), 5000);
    } catch {
      this.show('Cannot reach the Callout laptop.', true);
    }
  }

  protected async lookup() {
    this.busy.set(true);
    this.found.set(null);
    this.message.set('');
    try {
      const res = await fetch('/api/players/lookup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ profile: this.profile }),
      });
      const body = await res.json();
      if (res.ok) this.found.set(body);
      else this.show(body.error ?? `Error ${res.status}`, true);
    } catch {
      this.show('Cannot reach the Callout laptop.', true);
    } finally {
      this.busy.set(false);
    }
  }

  protected async add(p: Player) {
    this.busy.set(true);
    const err = await this.session.post('/api/players/register', { userId: p.userId, eventIds: [this.eventId()] });
    this.busy.set(false);
    if (err) {
      this.show(err, true);
      return;
    }
    this.show(`${p.gamerTag || 'Player'} is registered. start.gg adds them to the seeding within a minute.`, false);
    this.found.set(null);
    this.profile = '';
    this.added.emit(p.userId);
  }

  protected async anonymous() {
    const name = this.anonName.trim();
    window.open(attendeesUrl(this.tournamentSlug()), '_blank', 'noopener');
    let copied = false;
    try {
      await navigator.clipboard.writeText(name);
      copied = true;
    } catch {
      /* no clipboard on plain http */
    }
    this.show(`${copied ? 'Copied' : 'Name'}: "${name}". Add them on start.gg, then reload the seeds here.`, false);
  }

  private show(text: string, failed: boolean) {
    this.message.set(text);
    this.failed.set(failed);
  }
}
