import { setTimeout as sleep } from 'node:timers/promises';
import type { Page } from 'playwright';
import type { Broker } from './brokers.ts';
import { openPage } from './check-page.ts';
import type { Verdict } from './classify.ts';

export type Outcome = 'passed' | 'refused' | 'timed_out' | 'no_check' | 'skipped' | 'failed';

export interface ClickResult {
  outcome: Outcome;
  /** How many times the site served its human check. More than one means it came back. */
  checksServed: number;
  detail: string;
}

export interface ClickWaits {
  /** How long the user has to get through the check. */
  limitMs: number;
  /** How long a page without a check must stay that way before it counts. */
  settleMs: number;
  pollMs: number;
}

/** Opens the page and watches while the user deals with the human check. Never types, clicks or submits. */
export async function watchForUser(page: Page, broker: Broker, waits: ClickWaits): Promise<ClickResult> {
  let checksServed = 0;
  page.on('response', (response) => {
    const request = response.request();
    const mainPage = request.isNavigationRequest() && request.frame() === page.mainFrame();
    if (mainPage && response.headers()['cf-mitigated'] === 'challenge') checksServed += 1;
  });

  const opened = await openPage(page, broker);
  if (page.isClosed()) return { outcome: 'skipped', checksServed, detail: 'tab closed' };
  if ('label' in opened) return { outcome: 'failed', checksServed, detail: opened.detail };

  const started = Date.now();
  let checkSeen = false;
  let clearSince: number | null = null;
  let last: Verdict = { label: 'error', detail: 'the page could not be read' };

  while (Date.now() - started < waits.limitMs) {
    if (page.isClosed()) return { outcome: 'skipped', checksServed, detail: 'tab closed' };
    const verdict = await opened.look();
    if (verdict) last = verdict;
    if (verdict?.label === 'challenge') checkSeen = true;

    if (verdict && verdict.label !== 'challenge') {
      clearSince ??= Date.now();
      const settled = Date.now() - clearSince >= waits.settleMs;
      if (verdict.label === 'ok' || settled) return finish(verdict, checkSeen, checksServed);
    } else {
      clearSince = null;
    }
    await sleep(waits.pollMs);
  }
  return { outcome: 'timed_out', checksServed, detail: last.detail };
}

function finish(verdict: Verdict, checkSeen: boolean, checksServed: number): ClickResult {
  const { label, detail } = verdict;
  if (label === 'blocked') return { outcome: 'refused', checksServed, detail };
  if (label === 'ok' || label === 'drifted') return { outcome: checkSeen ? 'passed' : 'no_check', checksServed, detail };
  return { outcome: 'failed', checksServed, detail };
}
