import { Component, DestroyRef, ElementRef, computed, effect, inject, signal, viewChild } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SetData, SetState } from '../../core/models';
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
    <div class="screen">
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
      </aside>
    </div>
    <button class="fs" (click)="fullscreen()" title="Fullscreen (F)">⛶</button>
  `,
  styleUrl: './screen.scss',
})
export class Screen {
  private readonly live = inject(LiveService);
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
