/** A possible ladder result from the reporting player's side. */
export interface ScoreOption {
  label: string;
  mine: number;
  theirs: number;
}

/** Every valid result of a best-of-n match: wins first (3–0, 3–1, 3–2), then losses. */
export function scoreOptions(bestOf: number): ScoreOption[] {
  const need = Math.floor(bestOf / 2) + 1;
  const wins: ScoreOption[] = [];
  const losses: ScoreOption[] = [];
  for (let other = 0; other < need; other++) {
    wins.push({ label: `${need}–${other}`, mine: need, theirs: other });
    losses.unshift({ label: `${other}–${need}`, mine: other, theirs: need });
  }
  return [...wins, ...losses];
}

interface WakeLockSentinelLike {
  release(): Promise<void>;
}

/**
 * "Match found" alert: a chime, vibration and a blinking tab title, and a
 * screen wake lock while queued. Browsers only allow sound after a tap, so
 * unlock() runs on the Queue button.
 */
export class Alert {
  private ctx?: AudioContext;
  private lock?: WakeLockSentinelLike;
  private wantLock = false;
  private titleTimer?: ReturnType<typeof setInterval>;
  private originalTitle = '';

  unlock() {
    const AC = globalThis.AudioContext ?? (globalThis as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AC) return;
    this.ctx ??= new AC();
    void this.ctx.resume();
  }

  ring() {
    try {
      navigator.vibrate?.([300, 150, 300, 150, 300]);
    } catch {
      /* not supported */
    }
    this.chime();
    this.flashTitle('Match found!');
  }

  private chime() {
    const ctx = this.ctx;
    if (!ctx) return;
    const t0 = ctx.currentTime + 0.02;
    // Three rising notes, twice.
    [0, 0.6].forEach((offset) =>
      [660, 880, 1320].forEach((freq, i) => {
        const osc = ctx.createOscillator();
        const gain = ctx.createGain();
        osc.type = 'triangle';
        osc.frequency.value = freq;
        const t = t0 + offset + i * 0.13;
        gain.gain.setValueAtTime(0.0001, t);
        gain.gain.exponentialRampToValueAtTime(0.4, t + 0.02);
        gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.25);
        osc.connect(gain).connect(ctx.destination);
        osc.start(t);
        osc.stop(t + 0.3);
      }),
    );
  }

  private flashTitle(text: string) {
    if (typeof document === 'undefined' || this.titleTimer) return;
    this.originalTitle = document.title;
    let on = false;
    this.titleTimer = setInterval(() => {
      on = !on;
      document.title = on ? text : this.originalTitle;
    }, 800);
  }

  stopTitle() {
    if (!this.titleTimer) return;
    clearInterval(this.titleTimer);
    this.titleTimer = undefined;
    document.title = this.originalTitle;
  }

  /** Keeps the screen on (https only; the venue's http address can't). */
  async keepAwake(on: boolean) {
    this.wantLock = on;
    const wl = (navigator as { wakeLock?: { request(type: 'screen'): Promise<WakeLockSentinelLike> } }).wakeLock;
    if (on && !this.lock && wl) {
      try {
        const lock = await wl.request('screen');
        if (this.wantLock) this.lock = lock;
        else await lock.release();
      } catch {
        /* denied, or the tab is hidden */
      }
    } else if (!on && this.lock) {
      const lock = this.lock;
      this.lock = undefined;
      await lock.release().catch(() => undefined);
    }
  }
}
