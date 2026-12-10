import { Component, effect, inject, signal, untracked } from '@angular/core';
import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { InfoService } from '../../core/info.service';
import { SessionService } from '../../core/session.service';
import { Overview, TournamentSummary } from '../../core/models';
import { SetupCreate, UseSelection } from './create';
import { TunnelSettings } from './tunnel';

@Component({
  selector: 'app-setup',
  imports: [FormsModule, DatePipe, NgTemplateOutlet, SetupCreate, TunnelSettings],
  templateUrl: './setup.html',
  styleUrl: './setup.scss',
})
export class Setup {
  protected readonly live = inject(LiveService);
  protected readonly info = inject(InfoService);
  protected readonly session = inject(SessionService);
  private readonly router = inject(Router);

  protected readonly mine = signal<TournamentSummary[] | null>(null);
  protected readonly mineError = signal('');
  protected link = '';
  protected readonly overview = signal<Overview | null>(null);
  protected readonly selected = signal(new Set<string>());
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly notice = signal('');

  protected readonly oauth = signal<{ configured: boolean; clientId: string; redirectUri: string } | null>(null);
  protected clientId = '';
  protected clientSecret = '';

  constructor() {
    void this.loadMine();
    void this.loadOAuth();
    // Preselect what is currently configured, once the live snapshot arrives.
    let preselected = false;
    effect(() => {
      const cfg = this.live.snapshot()?.config;
      if (preselected || !cfg?.tournamentSlug) return;
      preselected = true;
      untracked(() => {
        this.selected.set(new Set(cfg.eventIds ?? []));
        if (!this.overview()) void this.pick(cfg.tournamentSlug);
      });
    });
  }

  /** OAuth app settings (only answered on the laptop itself). */
  private async loadOAuth() {
    try {
      const res = await fetch('/api/setup/oauth');
      if (!res.ok) return;
      const o = await res.json();
      this.oauth.set(o);
      this.clientId = o.clientId ?? '';
    } catch {
      /* not on the laptop, or server down */
    }
  }

  protected async saveOAuth() {
    const o = await this.post<{ configured: boolean; clientId: string; redirectUri: string }>('/api/setup/oauth', {
      clientId: this.clientId,
      clientSecret: this.clientSecret,
    });
    if (!o) return;
    this.oauth.set(o);
    this.clientSecret = '';
    await this.session.refresh();
  }

  private async loadMine() {
    try {
      const res = await fetch('/api/setup/tournaments');
      const data = await res.json();
      if (res.ok) this.mine.set(data);
      else this.mineError.set(data.error ?? `Error ${res.status}`);
    } catch {
      this.mineError.set('Cannot reach the BetterStartGG server.');
    }
  }

  /** Loads a tournament's events for selection. */
  protected async pick(slugOrLink: string) {
    const ov = await this.post<Overview>('/api/setup/lookup', { tournament: slugOrLink });
    if (!ov) return;
    // Switching tournaments clears the event selection.
    if (ov.slug !== this.overview()?.slug && ov.slug !== this.live.snapshot()?.config.tournamentSlug) {
      this.selected.set(new Set());
    }
    this.overview.set(ov);
  }

  protected toggle(id: string) {
    this.selected.update((s) => {
      const n = new Set(s);
      if (n.has(id)) n.delete(id);
      else n.add(id);
      return n;
    });
  }

  protected async save() {
    const ov = this.overview();
    if (!ov) return;
    const ok = await this.post('/api/setup', { tournamentSlug: ov.slug, eventIds: [...this.selected()] });
    if (ok) void this.router.navigateByUrl('/');
  }

  /** An event or tournament was set up from a template: select and sync it. */
  protected async onUse(u: UseSelection) {
    const same = u.slug === this.overview()?.slug;
    const ids = new Set(same ? this.selected() : []);
    for (const id of u.eventIds) ids.add(id);
    this.selected.set(ids);
    await this.pick(u.slug);
    const snap = await this.post('/api/setup', { tournamentSlug: u.slug, eventIds: [...ids] });
    if (snap) {
      this.notice.set(`Saved: syncing ${ids.size} event${ids.size === 1 ? '' : 's'} of ${this.overview()?.name}.`);
      void this.loadMine();
    }
  }

  protected isPast(t: TournamentSummary) {
    return t.endAt > 0 && t.endAt * 1000 < Date.now();
  }

  private async post<T>(url: string, body: unknown): Promise<T | null> {
    this.busy.set(true);
    this.error.set('');
    try {
      const res = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      const data = await res.json();
      if (!res.ok) {
        this.error.set(data.error ?? `Error ${res.status}`);
        return null;
      }
      return data as T;
    } catch {
      this.error.set('Cannot reach the BetterStartGG server.');
      return null;
    } finally {
      this.busy.set(false);
    }
  }
}
