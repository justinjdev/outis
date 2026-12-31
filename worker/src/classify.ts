// Rules adapted from auto-identity-remove (MIT). See THIRD_PARTY_NOTICES.md.

export type Label = 'ok' | 'drifted' | 'challenge' | 'blocked' | 'dead' | 'error';

export interface Verdict {
  label: Label;
  detail: string;
}

export interface PageFacts {
  /** Status of the last main-page response, so a cleared challenge does not leave its 403 behind. */
  status: number;
  requestedUrl: string;
  url: string;
  title: string;
  text: string;
  /** The response carried Cloudflare's challenge header. */
  cfChallenge: boolean;
  /** A bot-check element (not an ordinary form CAPTCHA) is on the page. */
  interstitial: boolean;
  /** An ordinary reCAPTCHA, hCaptcha or Turnstile widget is on the page. */
  captchaWidget: boolean;
  /** Selectors the broker definition relies on. Empty for manual brokers. */
  expected: string[];
  /** The expected selectors that match nothing visible. */
  missing: string[];
}

export interface NavigationFailure {
  failure: string;
}

const BLANK_CHARS = 20;
const SHORT_PAGE_CHARS = 2500;
/** Below this, a page with a CAPTCHA widget and no form is taken to be only the CAPTCHA. */
const CAPTCHA_ONLY_CHARS = 500;

const CHALLENGE_TITLE = /just a moment|attention required|are you a (?:human|robot)|robot or human|human verification|security check|checking your browser/i;
const CHALLENGE_TEXT = /(?:verify(?:ing)?|confirm) (?:that )?you are (?:a )?human|checking (?:if|that) the site connection is secure|checking your browser|enable javascript and cookies to continue|press (?:&|and) hold|performing security verification|(?:complete|solve|pass) the captcha/i;
const REFUSED_TEXT = /you have been blocked|access denied|access to this page has been denied|403 forbidden|error 1020|request blocked|request unsuccessful|too many requests|don't have permission to access/i;

/** Last two labels. Enough for the listed brokers, none of which use a suffix like co.uk. */
const site = (url: string): string => new URL(url).hostname.split('.').slice(-2).join('.');

function classifyFailure(message: string): Verdict {
  if (/ERR_NAME_NOT_RESOLVED/.test(message)) return { label: 'dead', detail: 'host does not resolve' };
  if (/ERR_CONNECTION_REFUSED/.test(message)) return { label: 'dead', detail: 'connection refused' };
  if (/timeout/i.test(message)) return { label: 'error', detail: 'timed out loading the page' };
  const code = message.match(/net::(ERR_\w+)/)?.[1];
  return { label: 'error', detail: `could not load the page${code ? ` (${code})` : ''}` };
}

export function classify(facts: PageFacts | NavigationFailure): Verdict {
  if ('failure' in facts) return classifyFailure(facts.failure);

  const { status, expected, missing, title, text } = facts;
  if (status === 404 || status === 410) return { label: 'dead', detail: `HTTP ${status}` };

  const formVisible = expected.length > 0 && missing.length === 0;
  const short = text.length < SHORT_PAGE_CHARS;

  if (!formVisible) {
    // Refusal wording first: Cloudflare's hard block page shares its title with its challenge page.
    if (short && REFUSED_TEXT.test(text) && !CHALLENGE_TEXT.test(text)) {
      return { label: 'blocked', detail: `HTTP ${status}, the page says access is refused` };
    }
    if (facts.cfChallenge || facts.interstitial || CHALLENGE_TITLE.test(title) || (short && CHALLENGE_TEXT.test(text))) {
      return { label: 'challenge', detail: `HTTP ${status}, a human check is in front of the page` };
    }
    if ([401, 403, 429, 451].includes(status)) return { label: 'blocked', detail: `HTTP ${status}` };
    if (status >= 400) return { label: 'error', detail: `HTTP ${status}` };
  }

  if (site(facts.url) !== site(facts.requestedUrl)) {
    return { label: 'drifted', detail: `redirected to ${new URL(facts.url).hostname}` };
  }

  const widget = facts.captchaWidget ? ', CAPTCHA on the page' : '';
  if (formVisible) return { label: 'ok', detail: `all ${expected.length} expected fields visible${widget}` };
  if (text.trim().length < BLANK_CHARS) return { label: 'error', detail: 'blank page' };
  if (expected.length === 0) return { label: 'ok', detail: `page answers, form not checked${widget}` };
  if (text.length < CAPTCHA_ONLY_CHARS && missing.length === expected.length && facts.captchaWidget) {
    return { label: 'challenge', detail: 'a CAPTCHA is on the page and the form is not visible' };
  }
  return { label: 'drifted', detail: `${missing.length} of ${expected.length} fields not visible: ${missing.join(' | ')}` };
}
