import assert from 'node:assert/strict';
import { test } from 'node:test';
import { classify, type PageFacts } from '../src/classify.ts';

const page = (over: Partial<PageFacts> = {}): PageFacts => ({
  status: 200,
  requestedUrl: 'https://www.example.com/optout',
  url: 'https://www.example.com/optout',
  title: 'Opt out',
  text: 'Remove my listing. '.repeat(20),
  cfChallenge: false,
  interstitial: false,
  captchaWidget: false,
  expected: ['#email', '#go'],
  missing: [],
  ...over,
});

const label = (over: Partial<PageFacts>) => classify(page(over)).label;

test('a page with every expected field visible is ok', () => {
  assert.equal(label({}), 'ok');
});

test('an inline CAPTCHA widget beside a visible form is still ok, and noted', () => {
  const result = classify(page({ captchaWidget: true }));
  assert.equal(result.label, 'ok');
  assert.match(result.detail, /CAPTCHA/);
});

test('a manual broker page that answers is ok', () => {
  assert.equal(label({ expected: [] }), 'ok');
});

test('404 is dead', () => {
  assert.equal(label({ status: 404, missing: ['#email', '#go'] }), 'dead');
});

test('a plain 403 is blocked', () => {
  assert.equal(label({ status: 403, title: '403 Forbidden', text: 'Forbidden', missing: ['#email', '#go'] }), 'blocked');
});

test('a 403 carrying a Cloudflare challenge is a challenge', () => {
  assert.equal(label({ status: 403, cfChallenge: true, missing: ['#email', '#go'] }), 'challenge');
});

test('a challenge that cleared and left the form visible is ok', () => {
  assert.equal(label({ status: 403, cfChallenge: true }), 'ok');
});

test('"sorry, you have been blocked" is blocked even at HTTP 200', () => {
  assert.equal(label({ text: 'Sorry, you have been blocked', missing: ['#email', '#go'] }), 'blocked');
});

test('a manual page showing "Just a moment" is a challenge, not ok', () => {
  assert.equal(label({ expected: [], title: 'Just a moment...', text: 'Checking' }), 'challenge');
});

test('a press-and-hold page is a challenge', () => {
  assert.equal(label({ status: 403, text: 'Press & Hold to confirm you are a human', missing: ['#email', '#go'] }), 'challenge');
});

test('a long real page that mentions access denied in passing is not a wall', () => {
  assert.equal(label({ expected: [], text: `${'Real content. '.repeat(300)} access denied` }), 'ok');
});

test('503 without a challenge is an error', () => {
  assert.equal(label({ status: 503, missing: ['#email', '#go'] }), 'error');
});

test('landing on another domain is drifted even if generic selectors match', () => {
  const result = classify(page({ url: 'https://parking.test/' }));
  assert.equal(result.label, 'drifted');
  assert.match(result.detail, /parking\.test/);
});

test('moving to another subdomain of the same site is not drift', () => {
  assert.equal(label({ url: 'https://privacy.example.com/optout' }), 'ok');
});

test('some fields missing is drifted and names them', () => {
  const result = classify(page({ missing: ['#go'], captchaWidget: true }));
  assert.equal(result.label, 'drifted');
  assert.match(result.detail, /#go/);
});

test('every field missing beside a CAPTCHA widget is a challenge', () => {
  assert.equal(label({ missing: ['#email', '#go'], captchaWidget: true }), 'challenge');
});

test('a blank page is an error, not drift and not ok', () => {
  assert.equal(label({ text: '', missing: ['#email', '#go'] }), 'error');
  assert.equal(label({ text: '', expected: [] }), 'error');
});

test('navigation failures: DNS is dead, timeout is error, neither echoes the URL', () => {
  const dns = classify({ failure: 'page.goto: net::ERR_NAME_NOT_RESOLVED at https://x.test/secret' });
  assert.equal(dns.label, 'dead');
  const timeout = classify({ failure: 'page.goto: Timeout 20000ms exceeded. https://x.test/secret' });
  assert.equal(timeout.label, 'error');
  const other = classify({ failure: 'page.goto: net::ERR_HTTP2_PROTOCOL_ERROR at https://x.test/secret' });
  assert.equal(other.label, 'error');
  assert.match(other.detail, /ERR_HTTP2_PROTOCOL_ERROR/);
  for (const r of [dns, timeout, other]) assert.doesNotMatch(r.detail, /secret/);
});

test('a full page with a CAPTCHA widget but no form has drifted, not been challenged', () => {
  assert.equal(label({ text: 'Privacy menu. '.repeat(60), missing: ['#email', '#go'], captchaWidget: true }), 'drifted');
});

test('an AWS "confirm you are human" page sent as HTTP 405 is a challenge', () => {
  assert.equal(label({ status: 405, text: "Let's confirm you are human. Complete the security check before continuing.", missing: ['#email', '#go'] }), 'challenge');
});
