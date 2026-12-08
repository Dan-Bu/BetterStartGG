import { Component, DestroyRef, ElementRef, effect, inject, input, signal, viewChild } from '@angular/core';

/**
 * Scales its content to fill the available box: shrinks big content and
 * enlarges small content up to `max`. The box takes the size its parent
 * gives it (use it as a flex/grid child with a definite height).
 */
@Component({
  selector: 'app-fit',
  template: `
    <div class="box" #box>
      <div class="inner" #inner [style.transform]="'scale(' + scale() + ')'">
        <ng-content />
      </div>
    </div>
  `,
  styles: `
    :host { display: block; min-height: 0; min-width: 0; }
    .box { width: 100%; height: 100%; overflow: hidden; }
    .inner { width: max-content; transform-origin: top left; }
  `,
})
export class Fit {
  readonly max = input(1.6);
  protected readonly scale = signal(1);
  private readonly box = viewChild.required<ElementRef<HTMLElement>>('box');
  private readonly inner = viewChild.required<ElementRef<HTMLElement>>('inner');

  constructor() {
    const ro = new ResizeObserver(() => this.fit());
    effect(() => {
      ro.disconnect();
      ro.observe(this.box().nativeElement);
      ro.observe(this.inner().nativeElement);
    });
    effect(() => {
      this.max();
      this.fit();
    });
    inject(DestroyRef).onDestroy(() => ro.disconnect());
  }

  private fit() {
    const box = this.box().nativeElement;
    const inner = this.inner().nativeElement;
    // offsetWidth/Height ignore the transform, so this measures natural size.
    const s = Math.min(this.max(), box.clientWidth / inner.offsetWidth, box.clientHeight / inner.offsetHeight);
    this.scale.set(Number.isFinite(s) && s > 0 ? s : 1);
  }
}
