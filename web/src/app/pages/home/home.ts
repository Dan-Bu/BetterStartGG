import { Component, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { InfoService } from '../../core/info.service';
import { SessionService } from '../../core/session.service';

/**
 * Start page, in two clearly separate parts: what players use (their
 * matches, the ladder, the brackets) and, on the laptop or for a logged-in
 * TO, the organizer tools with the QR codes to put up.
 */
@Component({
  selector: 'app-home',
  imports: [RouterLink],
  template: `
    <h1>{{ live.snapshot()?.overview?.name ?? 'Callout' }}</h1>
    @if (when(); as w) {
      <p class="when">{{ w }}</p>
    }

    <section class="part players">
      <h2>Players</h2>
      <div class="tiles">
        @if (live.events().length) {
          <a class="tile main" routerLink="/join">
            <strong>My matches</strong>
            <span>Your next match, reporting results, registering</span>
          </a>
        }
        @if (openLadders().length) {
          <a class="tile main" routerLink="/ladder">
            <strong>Play the ladder</strong>
            <span>{{ ladderLine() }}</span>
          </a>
        }
        @if (live.ladder()?.ladders?.length) {
          <a class="tile" routerLink="/ladders">
            <strong>Ladder leaderboards</strong>
            <span>Matches being played and rankings</span>
          </a>
        }
      </div>

      @if (live.snapshot()?.overview) {
        <h3>Brackets</h3>
        <div class="tiles">
          @for (e of live.events(); track e.id) {
            <a class="tile" [routerLink]="['/event', e.id]">
              <strong>{{ e.name }}</strong>
              <span>{{ e.videogame?.displayName }} · {{ e.numEntrants }} entrants</span>
            </a>
          } @empty {
            <p class="muted">No events selected yet.</p>
          }
        </div>
      } @else if (live.snapshot()) {
        <p class="muted">No tournament set up yet.</p>
      }
    </section>

    @if (organizer()) {
      <section class="part organizer">
        <h2>Organizer <span class="tag">TO only</span></h2>
        <div class="tiles">
          <a class="tile" routerLink="/to">
            <strong>
              TO dashboard
              @if (live.claims().length) {
                <span class="pill">{{ live.claims().length }} reported</span>
              }
              @if (problems()) {
                <span class="pill bad">{{ problems() }} to check</span>
              }
            </strong>
            <span>Call, start and report sets; sync with start.gg</span>
          </a>
          <a class="tile" routerLink="/setup">
            <strong>Event setup</strong>
            <span>Pick the tournament and events, login, internet access</span>
          </a>
          <a class="tile" routerLink="/ladder/manage">
            <strong>Manage ladders</strong>
            <span>Create ladders, open the queue, settle disputes, award points</span>
          </a>
          <a class="tile" routerLink="/screen">
            <strong>Projector</strong>
            <span>Brackets, matches on now and the ladder for a big screen</span>
          </a>
          @if (bracketSetupUrl(); as url) {
            <a class="tile external" [href]="url" target="_blank" rel="noopener">
              <strong>Bracket setup on start.gg</strong>
              <span>Restart a phase to change seeding after a bracket started. If start.gg asks you to log in, click again afterwards.</span>
            </a>
          }
        </div>

        @if (info.info.value(); as i) {
          <h3>QR code for players</h3>
          <p class="muted small">Opens the ladder; from there players reach their matches too.</p>
          @if (!publicUrl()) {
            <p class="reach">
              @switch (live.tunnel()?.state) {
                @case ('downloading') { Getting the internet link ready: downloading Cloudflare's tool… {{ live.tunnel()?.progress }} }
                @case ('starting') { Starting the internet link… }
                @case ('error') { The internet link has a problem and keeps retrying: {{ live.tunnel()?.error }} }
                @default {
                  These codes only work on the venue Wi-Fi.
                  <button type="button" [disabled]="tunnelBusy()" (click)="tunnelOn()">Also allow players on mobile data</button>
                }
              }
            </p>
            @if (tunnelError()) {
              <p class="error">{{ tunnelError() }}</p>
            }
          }
          <div class="qrs">
            @if (publicUrl(); as u) {
              <figure>
                <img [src]="'/api/qr?text=' + encode(u + '/ladder')" [alt]="'QR code for ' + u + '/ladder'" width="180" height="180" />
                <figcaption>From anywhere<br /><code>{{ u }}/ladder</code></figcaption>
              </figure>
            }
            @for (u of i.lanUrls; track u) {
              <figure>
                <img [src]="'/api/qr?text=' + encode(u + '/ladder')" [alt]="'QR code for ' + u + '/ladder'" width="180" height="180" />
                <figcaption>Venue Wi-Fi only<br /><code>{{ u }}/ladder</code></figcaption>
              </figure>
            } @empty {
              <p class="muted">No network address found. Is this laptop connected to the venue Wi-Fi?</p>
            }
          </div>
        }
      </section>
    }
  `,
  styles: `
    :host { display: block; max-width: 72rem; }
    h1 { margin-bottom: .2rem; }
    .when { margin: 0 0 1.25rem; color: var(--muted); font-size: .9rem; }
    @media (max-width: 30rem) {
      .part { padding: 1rem .95rem 1.1rem; border-radius: var(--radius); margin-bottom: 1rem; }
      .tiles { gap: .55rem; }
      .tile { padding: .85rem .95rem; }
    }
    .part { border-radius: var(--radius-lg); padding: 1.3rem 1.5rem 1.5rem; margin-bottom: 1.5rem; }
    .players { background: var(--surface); border: 1px solid var(--border); box-shadow: var(--shadow);
               background-image: linear-gradient(180deg, rgb(123 107 255 / .07), transparent 9rem); }
    .organizer { border: 1px dashed var(--border-strong);
                 background: repeating-linear-gradient(135deg, transparent 0 14px, rgb(255 181 71 / .018) 14px 28px); }
    h2 { margin: 0 0 1rem; font-size: 1.15rem; display: flex; align-items: center; gap: .6rem; }
    h2::before { content: ''; width: .55rem; height: .55rem; border-radius: 50%; background: var(--accent); box-shadow: 0 0 10px var(--accent); }
    .organizer h2::before { background: var(--warn); box-shadow: 0 0 10px var(--warn); }
    h3 { margin: 1.6rem 0 .65rem; font-size: .75rem; font-weight: 700; text-transform: uppercase; letter-spacing: .08em; color: var(--muted); }
    .tag { font-size: .68rem; font-weight: 700; text-transform: uppercase; letter-spacing: .08em; color: var(--warn);
           background: rgb(255 181 71 / .1); border: 1px solid rgb(255 181 71 / .35); border-radius: 999px; padding: .1rem .55rem; }
    .tiles { display: grid; gap: .75rem; grid-template-columns: repeat(auto-fill, minmax(15rem, 1fr)); }
    .tile { display: flex; flex-direction: column; gap: .3rem; padding: 1rem 1.1rem; border-radius: var(--radius); text-decoration: none;
            color: var(--text); background: var(--bg); border: 1px solid var(--border);
            transition: border-color var(--ease), background-color var(--ease), transform var(--ease); }
    .tile:hover, .tile:focus-visible { border-color: var(--accent); background: var(--surface-2); transform: translateY(-1px); outline: none; }
    .tile strong { display: flex; flex-wrap: wrap; align-items: center; gap: .4rem; font-weight: 650; }
    .tile strong::after { content: '→'; margin-left: auto; color: var(--faint); transition: color var(--ease), transform var(--ease); }
    .tile:hover strong::after { color: var(--accent-hover); transform: translateX(2px); }
    .tile.external strong::after { content: '↗'; }
    .tile span { color: var(--muted); font-size: .85rem; }
    .tile .pill { color: #1a1204; font-size: .7rem; }
    .tile .pill.bad { color: #fff; }
    .tile.main { background: linear-gradient(135deg, rgb(123 107 255 / .2), rgb(123 107 255 / .06)); border-color: rgb(123 107 255 / .45); }
    .tile.main:hover { background: linear-gradient(135deg, rgb(123 107 255 / .28), rgb(123 107 255 / .1)); }
    .organizer .tile:hover { border-color: var(--warn); }
    .organizer .tile:hover strong::after { color: var(--warn); }
    .small { font-size: .85rem; margin-top: -.3rem; }
    .reach { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem 1rem; color: var(--warn); }
    .qrs { display: flex; flex-wrap: wrap; gap: 1.5rem; }
    figure { margin: 0; text-align: center; font-size: .85rem; }
    figcaption { margin-top: .4rem; color: var(--muted); }
    img { background: #fff; padding: .5rem; border-radius: var(--radius); }
  `,
})
export class Home {
  protected readonly live = inject(LiveService);
  protected readonly info = inject(InfoService);
  private readonly session = inject(SessionService);
  protected encode = encodeURIComponent;
  protected readonly tunnelBusy = signal(false);
  protected readonly tunnelError = signal('');

  /** Organizer tools: on the laptop itself, or for a logged-in TO. */
  protected readonly organizer = computed(() => !!this.info.info.value()?.isLocal || this.session.isTO());
  protected readonly openLadders = computed(() => (this.live.ladder()?.ladders ?? []).filter((l) => l.open));
  protected readonly ladderLine = computed(() => {
    const open = this.openLadders();
    const queued = open.reduce((n, l) => n + l.queue.length, 0);
    const names = open.map((l) => l.name).join(', ');
    return `${names}${queued ? ` · ${queued} in queue` : ''}`;
  });
  /** Tournament date, e.g. "Sat, 13 Dec". */
  protected readonly when = computed(() => {
    const at = this.live.snapshot()?.overview?.startAt;
    return at ? new Date(at * 1000).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' }) : '';
  });
  /** start.gg's bracket setup page (Restart Phase lives there; the API can't). */
  protected readonly bracketSetupUrl = computed(() => {
    const slug = this.live.snapshot()?.overview?.slug;
    return slug ? `https://www.start.gg/admin/${slug}/bracket-setup` : null;
  });
  /** Outbox conflicts and rejected actions. */
  protected readonly problems = computed(() => {
    const o = this.live.outbox();
    return o ? o.conflicts + o.failed : 0;
  });
  /** Internet address while the tunnel runs. */
  protected readonly publicUrl = computed(() => {
    const t = this.live.tunnel();
    return t?.state === 'running' ? (t.url ?? null) : null;
  });

  /** Switches on "Players from anywhere" (Cloudflare tunnel); the QR codes follow once it runs. */
  protected async tunnelOn() {
    this.tunnelBusy.set(true);
    this.tunnelError.set('');
    this.tunnelError.set(await this.session.post('/api/tunnel', { enabled: true }));
    this.tunnelBusy.set(false);
  }
}
