import { Component, computed, inject } from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { LiveService } from './core/live.service';
import { SessionService } from './core/session.service';

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  templateUrl: './app.html',
  styleUrl: './app.scss',
})
export class App {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);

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
