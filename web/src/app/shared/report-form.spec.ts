import { TestBed } from '@angular/core/testing';
import { ReportPayload, SetData } from '../core/models';
import { ReportForm } from './report-form';

const set = {
  id: '1',
  identifier: 'A',
  bestOf: 3,
  slots: [{ entrant: { id: 10, name: 'Ann' } }, { entrant: { id: 20, name: 'Bob' } }],
} as unknown as SetData;

describe('ReportForm', () => {
  async function render(fullScore = false) {
    const fixture = TestBed.createComponent(ReportForm);
    fixture.componentRef.setInput('set', set);
    fixture.componentRef.setInput('fullScore', fullScore);
    let sent: ReportPayload | undefined;
    fixture.componentInstance.report.subscribe((r) => (sent = r));
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;
    const scoreButtons = (player: number) => el.querySelectorAll('.player')[player].querySelectorAll<HTMLButtonElement>('.score');
    return { fixture, el, scoreButtons, sent: () => sent };
  }

  it('starts at 0–0, so a 2–0 is one tap and Report', async () => {
    const { fixture, el, scoreButtons, sent } = await render();
    expect(scoreButtons(0)[0].classList).toContain('on');
    expect(scoreButtons(1)[0].classList).toContain('on');

    scoreButtons(0)[2].click();
    await fixture.whenStable();
    const submit = el.querySelector<HTMLButtonElement>('.submit')!;
    expect(submit.textContent).toContain('Ann wins 2–0');
    submit.click();
    expect(sent()).toEqual({ winnerId: '10', scores: { '10': 2, '20': 0 } });
  });

  it('a live update of the set keeps the tapped score', async () => {
    const { fixture, el, scoreButtons } = await render();
    scoreButtons(1)[2].click();
    fixture.componentRef.setInput('set', { ...set, state: 2 });
    await fixture.whenStable();
    expect(el.querySelector('.submit')!.textContent).toContain('Bob wins 2–0');
  });

  it('with fullScore, only a finished score counts; tapping a name gives them the games', async () => {
    const { fixture, el, scoreButtons, sent } = await render(true);
    const submit = el.querySelector<HTMLButtonElement>('.submit')!;
    scoreButtons(0)[1].click(); // 1–0 is no finished best of 3
    await fixture.whenStable();
    expect(submit.disabled).toBe(true);
    el.querySelectorAll<HTMLButtonElement>('.name')[1].click(); // Bob won
    await fixture.whenStable();
    expect(submit.textContent).toContain('Bob wins 2–1');
    submit.click();
    expect(sent()).toEqual({ winnerId: '20', scores: { '10': 1, '20': 2 } });
  });
});
