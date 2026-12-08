import { Component, DestroyRef, computed, inject, signal } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { InfoService } from './core/info.service';
import { LiveService } from './core/live.service';
import { SessionService } from './core/session.service';

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, RouterLink, RouterLinkActive, NgTemplateOutlet],
  host: { '(document:keydown.escape)': 'menu.set(false)' },
  templateUrl: './app.html',
  styleUrl: './app.scss',
})
export class App {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  private readonly info = inject(InfoService);
  /** Phone menu open. */
  protected readonly menu = signal(false);
  /** Organizer links: on the laptop itself, or for a logged-in TO. */
  protected readonly organizer = computed(() => !!this.info.info.value()?.isLocal || this.session.isTO());

  constructor() {
    // Close the phone menu after picking a page.
    const sub = inject(Router).events.subscribe((e) => {
      if (e instanceof NavigationEnd) this.menu.set(false);
    });
    inject(DestroyRef).onDestroy(() => sub.unsubscribe());
  }

  /** One line telling every device whether what it sees is current. */
  protected readonly banner = computed(() => {
    if (!this.live.connected()) return { kind: 'bad', text: 'Lost connection to the BetterStartGG laptop. Reconnecting…' };
    const s = this.live.status();
    if (!s || !s.configured || !s.hasToken) return null;
    // Only warn after an actual failure, not before the first poll has run.
    if (!s.online && s.lastError) {
      const ago = s.lastSync ? `last synced ${new Date(s.lastSync * 1000).toLocaleTimeString()}` : 'not synced yet';
      return { kind: 'warn', text: `start.gg unreachable (${ago}). Brackets may be out of date.` };
    }
    return null;
  });

  /** ok | bad | unknown (before the first poll). */
  protected readonly syncState = computed(() => {
    const s = this.live.status();
    if (!this.live.connected() || (s && !s.online && s.lastError)) return 'bad';
    return s?.online ? 'ok' : 'unknown';
  });
}
