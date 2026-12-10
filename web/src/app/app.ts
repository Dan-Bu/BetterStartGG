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
  /** Current path, for the tab bar. */
  private readonly path = signal('/');
  /** Bracket last looked at, so the Brackets tab goes back to it. */
  private readonly lastEvent = signal<string | null>(null);
  /**
   * Log in from the top bar: on the laptop that is the TO (who needs the
   * tournament rights); on other devices a player.
   */
  protected logIn() {
    this.session.login(this.info.info.value()?.isLocal ? 'to' : 'player');
  }

  /** Organizer links: on the laptop itself, or for a logged-in TO. */
  protected readonly organizer = computed(() => !!this.info.info.value()?.isLocal || this.session.isTO());

  constructor() {
    // Close the phone menu after picking a page.
    const sub = inject(Router).events.subscribe((e) => {
      if (!(e instanceof NavigationEnd)) return;
      this.menu.set(false);
      const path = e.urlAfterRedirects.split(/[?#]/)[0];
      this.path.set(path);
      const ev = /^\/event\/([^/]+)/.exec(path);
      if (ev) this.lastEvent.set(ev[1]);
    });
    inject(DestroyRef).onDestroy(() => sub.unsubscribe());
  }

  /** Phone tab bar: start page, brackets, my matches, ladder. Hidden on the projector. */
  protected readonly tabs = computed(() => {
    const path = this.path();
    if (path.startsWith('/screen')) return [];
    const events = this.live.events();
    const ladder = this.live.ladder();
    const me = this.session.me()?.userId;
    const tabs: { id: string; label: string; link: string; active: boolean; alert?: boolean }[] = [
      { id: 'home', label: 'Home', link: '/', active: path === '/' },
    ];
    if (events.length) {
      const last = this.lastEvent();
      const id = last && events.some((e) => e.id === last) ? last : events[0].id;
      tabs.push({ id: 'brackets', label: 'Brackets', link: `/event/${id}`, active: path.startsWith('/event/') });
      tabs.push({ id: 'matches', label: 'My matches', link: '/join', active: path === '/join' });
    }
    if (ladder?.ladders?.length) {
      // A dot while a ladder match waits for me.
      const waiting = !!me && (ladder.matches ?? []).some(
        (m) => m.state === 'accept' && m.players.some((p, i) => p.userId === me && !m.accepted[i]),
      );
      tabs.push({ id: 'ladder', label: 'Ladder', link: '/ladder', active: path === '/ladder' || path === '/ladders', alert: waiting });
    }
    return tabs;
  });

  /** One line telling every device whether what it sees is current. */
  protected readonly banner = computed(() => {
    if (!this.live.connected()) return { kind: 'bad', text: 'Lost connection to the Callout laptop. Reconnecting…' };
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
