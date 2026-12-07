import { Component, DestroyRef, ElementRef, computed, effect, inject, signal, viewChild } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { InfoService } from '../../core/info.service';
import { LadderMatch, SetData, SetState } from '../../core/models';
import { Bracket } from '../../bracket/bracket';
import { SetCard } from '../../bracket/set-card';

interface Slide {
  eventName: string;
  phaseName: string;
  groupId: string;
  groupLabel: string;
  bracketType: string | null;
}

const SLIDE_SECONDS = 20;

/** Projector / stream screen: cycles through all brackets, shows what's on now. */
@Component({
  selector: 'app-screen',
  imports: [Bracket, SetCard],
  host: { '(document:keydown)': 'onKey($event)' },
  template: `
    <div class="screen" [class.with-ladder]="showLadder()">
      <section class="main">
        @if (slide(); as s) {
          <header>
            <h1>{{ s.eventName }}</h1>
            <span class="muted">{{ s.phaseName }}{{ s.groupLabel }}</span>
            <span class="dots">
              @for (x of slides(); track x.groupId; let i = $index) {
                <span [class.on]="i === index()"></span>
              }
            </span>
          </header>
          <div class="fit" #fit>
            <div class="fit-inner" #fitInner [style.transform]="'scale(' + scale() + ')'">
              <app-bracket [sets]="sets()" [bracketType]="s.bracketType" />
            </div>
          </div>
        } @else {
          <p class="muted">No brackets to show yet.</p>
        }
      </section>
      <aside>
        <h2>On now</h2>
        @for (x of active(); track x.id) {
          <app-set-card [set]="x" />
        } @empty {
          <p class="muted">No sets called.</p>
        }
        @if (reportUrl(); as u) {
          <div class="qr">
            <img [src]="'/api/qr?text=' + encode(u)" width="132" height="132" alt="" />
            <span>Report your result on your phone<br /><code>{{ u }}</code></span>
          </div>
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
              @for (s of l.standings.slice(0, 5); track s.userId) {
                <div class="top"><span>{{ s.place }}. {{ s.tag }}</span><span class="muted">{{ s.rating }}</span></div>
              }
            </div>
          }
          @if (ladderUrl(); as u) {
            <div class="qr">
              <img [src]="'/api/qr?text=' + encode(u)" width="132" height="132" alt="" />
              <span>Play the ladder<br /><code>{{ u }}</code></span>
            </div>
          }
        </aside>
      }
    </div>
    <button class="fs" (click)="fullscreen()" title="Fullscreen (F)">⛶</button>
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
  /** Where players report. */
  protected readonly reportUrl = computed(() => {
    const u = this.baseUrl();
    return u ? u + '/report' : null;
  });
  protected readonly ladderUrl = computed(() => {
    const u = this.baseUrl();
    return u ? u + '/ladder' : null;
  });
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
  protected readonly index = signal(0);
  /** Scales the bracket to fill the projector (shrinks big ones, enlarges small ones up to 1.6×). */
  protected readonly scale = signal(1);
  private readonly fitBox = viewChild<ElementRef<HTMLElement>>('fit');
  private readonly fitInner = viewChild<ElementRef<HTMLElement>>('fitInner');

  protected readonly slides = computed<Slide[]>(() =>
    this.live.events().flatMap((e) =>
      [...(e.phases ?? [])]
        .sort((a, b) => (a.phaseOrder ?? 0) - (b.phaseOrder ?? 0))
        .flatMap((p) => {
          const groups = p.phaseGroups?.nodes ?? [];
          return groups.map((g) => ({
            eventName: e.name ?? '',
            phaseName: p.name ?? '',
            groupId: g.id,
            groupLabel: groups.length > 1 ? ` · Pool ${g.displayIdentifier}` : '',
            bracketType: g.bracketType ?? p.bracketType ?? null,
          }));
        }),
    ),
  );

  protected readonly slide = computed(() => {
    const all = this.slides();
    return all.length ? all[this.index() % all.length] : null;
  });

  protected readonly sets = computed(() => {
    const s = this.slide();
    return s ? this.live.setsOf(s.groupId) : [];
  });

  /** Called / in-progress sets across all brackets, by station. */
  protected readonly active = computed<SetData[]>(() =>
    this.slides()
      .flatMap((s) => this.live.setsOf(s.groupId))
      .filter((x) => x.state === SetState.Called || x.state === SetState.InProgress)
      .sort((a, b) => (a.station?.number ?? 999) - (b.station?.number ?? 999)),
  );

  constructor() {
    const timer = setInterval(() => this.next(1), SLIDE_SECONDS * 1000);
    const ro = new ResizeObserver(() => this.fit());
    // The bracket container appears once data is loaded: (re)observe whenever it changes.
    effect(() => {
      const box = this.fitBox()?.nativeElement;
      const inner = this.fitInner()?.nativeElement;
      ro.disconnect();
      if (box) ro.observe(box);
      if (inner) ro.observe(inner);
    });
    inject(DestroyRef).onDestroy(() => {
      clearInterval(timer);
      ro.disconnect();
    });
  }

  private fit() {
    const box = this.fitBox()?.nativeElement;
    const inner = this.fitInner()?.nativeElement;
    if (!box || !inner) return;
    // offsetWidth/Height ignore the transform, so this measures natural size.
    const s = Math.min(1.6, box.clientWidth / inner.offsetWidth, box.clientHeight / inner.offsetHeight);
    this.scale.set(Number.isFinite(s) && s > 0 ? s : 1);
  }

  protected next(d: number) {
    const n = this.slides().length || 1;
    this.index.update((i) => (i + d + n) % n);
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
