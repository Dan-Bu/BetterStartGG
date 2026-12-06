import { Component, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { InfoService } from '../../core/info.service';

@Component({
  selector: 'app-home',
  imports: [RouterLink],
  template: `
    @if (live.snapshot(); as snap) {
      @if (snap.overview) {
        <h1>{{ snap.overview.name }}</h1>
        <div class="events">
          @for (e of live.events(); track e.id) {
            <a class="event" [routerLink]="['/event', e.id]">
              <strong>{{ e.name }}</strong>
              <span class="muted">{{ e.videogame?.displayName }} · {{ e.numEntrants }} entrants</span>
            </a>
          } @empty {
            <p class="muted">No events selected.</p>
          }
        </div>
      } @else {
        <h1>BetterStartGG</h1>
        <p class="muted">No tournament set up yet.</p>
      }
    }

    @if (info.info.value(); as i) {
      @if (i.isLocal) {
        <p><a routerLink="/setup" class="button">Tournament setup</a> <a routerLink="/screen" class="button">Projector mode</a></p>
        <h2>Join on venue Wi-Fi</h2>
        <div class="qrs">
          @for (u of i.lanUrls; track u) {
            <figure>
              <img [src]="'/api/qr?text=' + encode(u)" [alt]="'QR code for ' + u" width="200" height="200" />
              <figcaption><code>{{ u }}</code></figcaption>
            </figure>
          } @empty {
            <p class="muted">No network address found. Is this laptop connected to the venue Wi-Fi?</p>
          }
        </div>
      }
    }
  `,
  styles: `
    .events { display: grid; gap: 0.75rem; grid-template-columns: repeat(auto-fill, minmax(16rem, 1fr)); }
    .event { display: flex; flex-direction: column; padding: 1rem; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; color: var(--text); text-decoration: none; }
    .event:hover { border-color: var(--accent); }
    .qrs { display: flex; flex-wrap: wrap; gap: 1.5rem; }
    figure { margin: 0; text-align: center; }
    img { background: #fff; padding: 0.5rem; border-radius: 8px; }
  `,
})
export class Home {
  protected readonly live = inject(LiveService);
  protected readonly info = inject(InfoService);
  protected encode = encodeURIComponent;
}
