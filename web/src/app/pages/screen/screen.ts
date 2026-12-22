import { Component, DestroyRef, computed, inject, input, signal } from '@angular/core';
import { Router } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { InfoService } from '../../core/info.service';
import { LadderMatch, LadderStanding, SetData, SetState } from '../../core/models';
import { Bracket } from '../../bracket/bracket';
import { Fit } from '../../shared/fit';

interface BracketView {
  groupId: string;
  eventName: string;
  /** Phase and pool, when the event has more than one bracket. */
  detail: string;
  bracketType: string | null;
}

/** Shape of an overview tile that brackets fill best (they run wide). */
const TILE_ASPECT = 2;

/**
 * Projector / stream screen. Views: an overview that fits every bracket on
 * one screen, or one bracket. The view is in the URL (?view=<group id>), so
 * each screen can be bookmarked; arrow keys switch. Also shows what's on now
 * and the ladder.
 */
@Component({
  selector: 'app-screen',
  imports: [Bracket, Fit],
  host: { '(document:keydown)': 'onKey($event)', '(document:mousemove)': 'wake()' },
  template: `
    <div class="screen">
      <section class="main">
        <nav class="views" [class.hide]="!chrome()">
          <button type="button" [class.on]="current() === null" (click)="show(null)">Overview</button>
          @for (b of brackets(); track b.groupId) {
            <button type="button" [class.on]="current()?.groupId === b.groupId" (click)="show(b.groupId)">
              {{ b.eventName }}{{ b.detail ? ' · ' + b.detail : '' }}
            </button>
          }
        </nav>
        @if (current(); as b) {
          <header>
            <h1>{{ b.eventName }}</h1>
            <span class="muted">{{ b.detail }}</span>
          </header>
          <app-fit class="grow">
            <app-bracket [sets]="setsOf(b.groupId)" [bracketType]="b.bracketType" />
          </app-fit>
        } @else if (overview().length) {
          <div class="tiles" [style.grid-template-columns]="'repeat(' + grid().cols + ', minmax(0, 1fr))'"
               [style.grid-template-rows]="'repeat(' + grid().rows + ', minmax(0, 1fr))'">
            @for (b of overview(); track b.groupId) {
              <div class="tile">
                <h2>{{ b.eventName }} <span class="muted">{{ b.detail }}</span></h2>
                <app-fit class="grow" [max]="1.2">
                  <app-bracket [sets]="setsOf(b.groupId)" [bracketType]="b.bracketType" />
                </app-fit>
              </div>
            }
          </div>
        } @else {
          <p class="muted">No brackets to show yet.</p>
        }
      </section>
      <div class="side" [class.with-ladder]="showLadder()">
      <aside class="on-now">
        <h2>On now</h2>
        @for (x of active(); track x.key) {
          <div class="now" [class.live]="x.set.state === SetState.InProgress">
            @if (x.set.station?.number; as n) {
              <div class="stn">
                <span class="lbl">Station</span>
                <span class="num">{{ n }}</span>
              </div>
            }
            <div class="who">
              <div class="p">{{ player(x.set, 0) }}</div>
              <div class="vs">vs</div>
              <div class="p">{{ player(x.set, 1) }}</div>
              @if (x.event) {
                <div class="game">{{ x.event }}</div>
              }
              <div class="meta">
                {{ x.set.fullRoundText }} ·
                <span class="state">{{ x.set.state === SetState.InProgress ? 'playing' : 'called' }}</span>
              </div>
            </div>
          </div>
        } @empty {
          <p class="muted">No sets called.</p>
        }
      </aside>
      @if (showLadder()) {
        <aside class="ladder">
          <h2>Ladder</h2>
          @for (m of ladderMatches(); track m.id) {
            <div class="lm" [class.found]="m.state === 'accept'">
              <div class="names">
                <span>{{ m.players[0].tag }}</span>
                <span class="muted">vs</span>
                <span>{{ m.players[1].tag }}</span>
              </div>
              <div class="muted small">{{ ladderName(m.ladderId) }} · {{ matchState(m) }}</div>
            </div>
          } @empty {
            <p class="muted">No ladder matches right now.</p>
          }
          @for (l of openLadders(); track l.id) {
            <div class="lq">
              <strong>{{ l.name }}</strong>
              <span class="muted">{{ l.queue.length }} in queue</span>
              @for (s of ranked(l.standings); track s.userId) {
                <div class="top"><span>{{ s.place }}. {{ s.tag }}</span><span class="muted">{{ s.rating }}</span></div>
              }
            </div>
          }
        </aside>
      }
      @if (ladderUrl(); as u) {
        <div class="qr">
          <img [src]="'/api/qr?text=' + encode(u)" alt="" />
          <span>
            <strong>Play the ladder</strong><br />
            Scan with your phone{{ isPublic() ? '' : ' (venue Wi-Fi)' }}<br /><code>{{ u }}</code>
          </span>
        </div>
      }
      </div>
    </div>
    <button class="fs" [class.hide]="!chrome()" (click)="fullscreen()" title="Fullscreen (F)">⛶</button>
  `,
  styleUrl: './screen.scss',
})
export class Screen {
  private readonly live = inject(LiveService);
  private readonly info = inject(InfoService);
  protected readonly encode = encodeURIComponent;
  /** Address for phones: the internet one while the tunnel runs, else the first LAN address. */
  private readonly baseUrl = computed(() => {
    const t = this.live.tunnel();
    if (t?.state === 'running' && t.url) return t.url;
    return this.info.info.value()?.lanUrls?.[0] ?? null;
  });
  /** The QR code points at the internet address (tunnel running). */
  protected readonly isPublic = computed(() => {
    const t = this.live.tunnel();
    return t?.state === 'running' && !!t.url;
  });
  /** Ladder page for phones; its QR code is always on screen. */
  protected readonly ladderUrl = computed(() => {
    const u = this.baseUrl();
    return u ? u + '/ladder' : null;
  });
  /** Top 5 players who have played (newcomers have no place yet). */
  protected ranked(st: LadderStanding[]) {
    return st.filter((s) => s.place > 0).slice(0, 5);
  }
  protected readonly openLadders = computed(() => (this.live.ladder()?.ladders ?? []).filter((l) => l.open));
  /** Ladder matches being played, newest offers first. */
  protected readonly ladderMatches = computed(() =>
    (this.live.ladder()?.matches ?? []).filter((m) => m.state !== 'disputed').sort((a, b) => b.id - a.id),
  );
  protected readonly showLadder = computed(() => this.openLadders().length > 0 || this.ladderMatches().length > 0);

  protected ladderName(id: number) {
    return this.live.ladder()?.ladders.find((l) => l.id === id)?.name ?? 'Ladder';
  }

  protected matchState(m: LadderMatch) {
    return m.state === 'accept' ? 'match found' : m.state === 'playing' ? `playing · Bo${m.bestOf}` : 'reporting';
  }
  private readonly router = inject(Router);
  /** ?view=<phase group id>; anything else is the overview. */
  readonly view = input<string>();
  /** View buttons and the fullscreen button hide while the mouse rests. */
  protected readonly chrome = signal(true);
  private chromeTimer?: ReturnType<typeof setTimeout>;

  /** Every bracket (phase group) of the selected events, in event and phase order. */
  protected readonly brackets = computed<BracketView[]>(() =>
    this.live.events().flatMap((e) => {
      const phases = [...(e.phases ?? [])].sort((a, b) => (a.phaseOrder ?? 0) - (b.phaseOrder ?? 0));
      const many = phases.reduce((n, p) => n + (p.phaseGroups?.nodes?.length ?? 0), 0) > 1;
      return phases.flatMap((p) => {
        const groups = p.phaseGroups?.nodes ?? [];
        return groups.map((g) => ({
          groupId: g.id,
          eventName: e.name ?? '',
          detail: many ? `${p.name ?? ''}${groups.length > 1 ? ` · Pool ${g.displayIdentifier}` : ''}` : '',
          bracketType: g.bracketType ?? p.bracketType ?? null,
        }));
      });
    }),
  );

  /** The bracket shown alone, or null for the overview. */
  protected readonly current = computed(() => this.brackets().find((b) => b.groupId === this.view()) ?? null);

  /** Overview: brackets that have sets. */
  // Brackets with players in them: a phase still waiting for pools stays off the wall.
  protected readonly overview = computed(() =>
    this.brackets().filter((b) => this.live.setsOf(b.groupId).some((s) => s.slots?.some((sl) => sl.entrant))),
  );

  /** Columns and rows for the overview, so tiles come out about TILE_ASPECT wide. */
  protected readonly grid = computed(() => {
    const n = Math.max(1, this.overview().length);
    const area = this.screenAspect();
    let best = { cols: 1, rows: n, off: Infinity };
    for (let cols = 1; cols <= n; cols++) {
      const rows = Math.ceil(n / cols);
      const off = Math.abs(Math.log((area * rows) / cols / TILE_ASPECT));
      if (off < best.off) best = { cols, rows, off };
    }
    return best;
  });
  private readonly win = signal({ w: window.innerWidth, h: window.innerHeight });
  /** Width / height of the bracket area (window minus the side columns and header). */
  private readonly screenAspect = computed(() => {
    const side = (this.showLadder() ? 32 : 18) * 16;
    return Math.max(0.5, (this.win().w - side) / Math.max(1, this.win().h - 64));
  });

  protected setsOf(groupId: string) {
    return this.live.setsOf(groupId);
  }

  protected readonly SetState = SetState;

  /** Called / in-progress sets across all brackets, by station; event named when there are several. */
  protected readonly active = computed(() => {
    const brackets = this.brackets();
    const several = new Set(brackets.map((b) => b.eventName)).size > 1;
    return brackets
      .flatMap((b) =>
        this.live
          .setsOf(b.groupId)
          .filter((x) => x.state === SetState.Called || x.state === SetState.InProgress)
          .map((set) => ({ key: `${b.groupId}|${set.identifier ?? set.id}`, set, event: several ? b.eventName : '' })),
      )
      .sort((a, b) => (a.set.station?.number ?? 999) - (b.set.station?.number ?? 999));
  });

  protected player(s: SetData, i: number) {
    return s.slots?.[i]?.entrant?.name ?? '—';
  }

  constructor() {
    const measure = () => this.win.set({ w: window.innerWidth, h: window.innerHeight });
    window.addEventListener('resize', measure);
    this.wake();
    inject(DestroyRef).onDestroy(() => {
      window.removeEventListener('resize', measure);
      clearTimeout(this.chromeTimer);
    });
  }

  protected wake() {
    this.chrome.set(true);
    clearTimeout(this.chromeTimer);
    this.chromeTimer = setTimeout(() => this.chrome.set(false), 3000);
  }

  protected show(groupId: string | null) {
    void this.router.navigate([], { queryParams: { view: groupId }, replaceUrl: true });
  }

  /** Arrow keys step through overview → each bracket → overview. */
  protected next(d: number) {
    const ids = [null, ...this.brackets().map((b) => b.groupId)];
    const i = Math.max(0, ids.indexOf(this.current()?.groupId ?? null));
    this.show(ids[(i + d + ids.length) % ids.length]);
  }

  protected onKey(e: KeyboardEvent) {
    if (e.key === 'ArrowRight' || e.key === ' ') this.next(1);
    else if (e.key === 'ArrowLeft') this.next(-1);
    else if (e.key === 'f' || e.key === 'F') this.fullscreen();
  }

  protected fullscreen() {
    if (document.fullscreenElement) void document.exitFullscreen();
    else void document.documentElement.requestFullscreen();
  }
}
