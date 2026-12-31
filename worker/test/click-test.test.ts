import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { after, before, test } from 'node:test';
import { chromium, type Browser, type Page } from 'playwright';
import type { Broker } from '../src/brokers.ts';
import { watchForUser, type ClickResult } from '../src/click-test.ts';

const FORM = '<h1>Opt out of our listings</h1><input name="email"><button type="submit">Send</button>';
const CHALLENGE = '<title>Just a moment...</title><button id="human" onclick="document.cookie=\'clicks=\' + (1 + Number((document.cookie.match(/clicks=(\\d+)/) || [0, 0])[1])); location.reload()">Verify you are human</button>';

let server: Server;
let browser: Browser;
let base: string;

before(async () => {
  server = createServer((req, res) => {
    const clicks = Number(req.headers.cookie?.match(/clicks=(\d+)/)?.[1] ?? 0);
    const needed = { '/open': 0, '/one-click': 1, '/two-clicks': 2, '/never': Infinity, '/refuses': 1 }[req.url ?? ''] ?? 0;
    if (clicks < needed) return res.writeHead(403, { 'content-type': 'text/html', 'cf-mitigated': 'challenge' }).end(CHALLENGE);
    if (req.url === '/refuses') return res.writeHead(403, { 'content-type': 'text/html' }).end('Sorry, you have been blocked');
    return res.writeHead(200, { 'content-type': 'text/html' }).end(FORM);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  browser = await chromium.launch();
});

after(async () => {
  await browser.close();
  server.close();
});

async function run(path: string, user: (page: Page) => Promise<void> = async () => {}): Promise<ClickResult> {
  const broker: Broker = { kind: 'form', name: 'Test', url: base + path, fields: { 'input[name="email"]': 'email' }, submit: 'button[type="submit"]' };
  const context = await browser.newContext();
  const page = await context.newPage();
  const [result] = await Promise.all([
    watchForUser(page, broker, { limitMs: 2500, settleMs: 500, pollMs: 100 }),
    user(page),
  ]);
  await context.close();
  return result;
}

const click = (page: Page) => page.locator('#human').click();

test('a check that accepts the click is passed', async () => {
  const result = await run('/one-click', click);
  assert.equal(result.outcome, 'passed');
  assert.equal(result.checksServed, 1);
});

test('a check that comes back once is still passed, and both are counted', async () => {
  const result = await run('/two-clicks', async (page) => {
    await Promise.all([page.waitForEvent('load'), page.locator('#human').waitFor()]);
    await Promise.all([page.waitForEvent('load'), click(page)]);
    await click(page);
  });
  assert.equal(result.outcome, 'passed');
  assert.equal(result.checksServed, 2);
});

test('a check nobody passes times out', async () => {
  assert.equal((await run('/never')).outcome, 'timed_out');
});

test('a refusal after the click is refused', async () => {
  assert.equal((await run('/refuses', click)).outcome, 'refused');
});

test('a page with no check is reported as such, not as a pass', async () => {
  assert.equal((await run('/open')).outcome, 'no_check');
});

test('closing the tab skips the site', async () => {
  const result = await run('/never', async (page) => {
    await page.locator('#human').waitFor();
    await page.close();
  });
  assert.equal(result.outcome, 'skipped');
});
