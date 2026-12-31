import type { Page, Response } from 'playwright';
import type { Broker } from './brokers.ts';
import { classify, type PageFacts, type Verdict } from './classify.ts';

export interface Waits {
  /** How long a script-drawn form gets to appear. */
  settleMs: number;
  /** How long a challenge gets to clear without anyone touching it. */
  challengeMs: number;
  pollMs: number;
}

export const DEFAULT_WAITS: Waits = { settleMs: 6000, challengeMs: 12000, pollMs: 500 };

const NAVIGATION_TIMEOUT_MS = 20000;

const INTERSTITIAL = '#challenge-running, #challenge-form, #challenge-stage, #px-captcha, iframe[src*="captcha-delivery.com"]';
const CAPTCHA_WIDGET = '.g-recaptcha, .h-captcha, .cf-turnstile, iframe[src*="recaptcha"], iframe[src*="hcaptcha.com"], iframe[src*="challenges.cloudflare.com"]';

const errorText = (error: unknown): string => (error instanceof Error ? error.message : String(error));

const expectedSelectors = (broker: Broker): string[] =>
  broker.kind === 'form' ? [...Object.keys(broker.fields), broker.submit] : [];

async function readFacts(page: Page, broker: Broker, response: Response): Promise<PageFacts> {
  const expected = expectedSelectors(broker);
  const visible = await Promise.all(
    expected.map((selector) => page.locator(selector).filter({ visible: true }).count()),
  );
  const seen = await page.evaluate(([interstitial, widget]) => ({
    title: document.title,
    text: document.body?.innerText ?? '',
    interstitial: document.querySelector(interstitial) !== null,
    captchaWidget: document.querySelector(widget) !== null,
  }), [INTERSTITIAL, CAPTCHA_WIDGET] as const);

  return {
    ...seen,
    status: response.status(),
    cfChallenge: response.headers()['cf-mitigated'] === 'challenge',
    requestedUrl: broker.url,
    url: page.url(),
    expected,
    missing: expected.filter((_, i) => visible[i] === 0),
  };
}

export interface OpenedPage {
  /** Judges the page as it is right now. Null while it is navigating. */
  look: () => Promise<Verdict | null>;
}

/** Opens the opt-out page once. Returns a verdict instead if it could not be loaded. */
export async function openPage(page: Page, broker: Broker): Promise<OpenedPage | Verdict> {
  let latest: Response | null = null;
  page.on('response', (response) => {
    const request = response.request();
    if (request.isNavigationRequest() && request.frame() === page.mainFrame()) latest = response;
  });

  let first: Response | null;
  try {
    first = await page.goto(broker.url, { waitUntil: 'domcontentloaded', timeout: NAVIGATION_TIMEOUT_MS });
  } catch (error) {
    return classify({ failure: errorText(error) });
  }
  if (!first) return { label: 'error', detail: 'no response' };

  const loaded = first;
  return {
    look: async () => {
      try {
        return classify(await readFacts(page, broker, latest ?? loaded));
      } catch {
        return null;
      }
    },
  };
}

/** Opens the opt-out page once and looks at it. Never types, clicks or submits. */
export async function checkPage(page: Page, broker: Broker, waits: Waits = DEFAULT_WAITS): Promise<Verdict> {
  const opened = await openPage(page, broker);
  if ('label' in opened) return opened;

  const started = Date.now();
  let verdict: Verdict = { label: 'error', detail: 'the page could not be read' };
  for (;;) {
    verdict = (await opened.look()) ?? verdict;
    const elapsed = Date.now() - started;
    const settledOk = verdict.label === 'ok' && (broker.kind === 'form' || elapsed >= waits.settleMs / 2);
    if (settledOk || verdict.label === 'blocked' || verdict.label === 'dead') return verdict;
    if (elapsed >= (verdict.label === 'challenge' ? waits.challengeMs : waits.settleMs)) return verdict;
    await page.waitForTimeout(waits.pollMs);
  }
}
