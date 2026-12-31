import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { after, before, beforeEach, test } from 'node:test';
import { chromium, type Browser } from 'playwright';
import type { Broker } from '../src/brokers.ts';
import { checkPage } from '../src/check-page.ts';

const FORM = '<h1>Opt out of our listings</h1><form action="/submitted" method="post"><input name="email" value=""><button type="submit">Send</button></form>';
const LATE = `<p>Loading the opt-out form now</p><script>setTimeout(() => { document.body.innerHTML = ${JSON.stringify(FORM)} }, 700)</script>`;
const HIDDEN = '<p>We changed our opt-out process.</p><form style="display:none"><input name="email"><button type="submit">Send</button></form>';

let server: Server;
let browser: Browser;
let base: string;
let requests: string[] = [];
let challengeVisits = 0;

before(async () => {
  server = createServer((req, res) => {
    const path = req.url ?? '/';
    if (path !== '/favicon.ico') requests.push(`${req.method} ${path}`);
    const send = (status: number, body: string, headers = {}) =>
      res.writeHead(status, { 'content-type': 'text/html', ...headers }).end(body);
    if (path === '/form') return send(200, FORM);
    if (path === '/late') return send(200, LATE);
    if (path === '/hidden') return send(200, HIDDEN);
    if (path === '/clears') {
      challengeVisits += 1;
      return challengeVisits === 1
        ? send(403, '<title>Just a moment...</title><script>setTimeout(() => location.reload(), 600)</script>', { 'cf-mitigated': 'challenge' })
        : send(200, FORM);
    }
    if (path === '/refused') return send(403, '<h1>Forbidden</h1>');
    return send(404, 'gone');
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  browser = await chromium.launch();
});

after(async () => {
  await browser.close();
  server.close();
});

beforeEach(() => { requests = []; });

const waits = { settleMs: 2000, challengeMs: 4000, pollMs: 100 };

async function check(path: string) {
  const broker: Broker = {
    kind: 'form', name: 'Test', url: base + path,
    fields: { 'input[name="email"]': 'email' }, submit: 'button[type="submit"]:has-text("Send")',
  };
  const page = await browser.newPage();
  try {
    const result = await checkPage(page, broker, waits);
    const typed = await page.locator('input').evaluateAll((els) => els.map((el) => (el as HTMLInputElement).value).join(''));
    return { ...result, typed };
  } finally {
    await page.close();
  }
}

test('a visible form is ok, loaded once, with nothing typed or submitted', async () => {
  const result = await check('/form');
  assert.equal(result.label, 'ok');
  assert.equal(result.typed, '');
  assert.deepEqual(requests, ['GET /form']);
});

test('a form drawn late by a script is ok', async () => {
  assert.equal((await check('/late')).label, 'ok');
});

test('a form that exists but is hidden is drifted', async () => {
  assert.equal((await check('/hidden')).label, 'drifted');
});

test('a challenge that clears by itself is judged on the page behind it', async () => {
  assert.equal((await check('/clears')).label, 'ok');
});

test('a flat 403 is blocked and not reloaded', async () => {
  assert.equal((await check('/refused')).label, 'blocked');
  assert.deepEqual(requests, ['GET /refused']);
});

test('a refused connection is dead', async () => {
  const closed = createServer();
  await new Promise<void>((resolve) => closed.listen(0, '127.0.0.1', resolve));
  const { port } = closed.address() as AddressInfo;
  await new Promise((resolve) => closed.close(resolve));
  const broker: Broker = { kind: 'manual', name: 'Gone', url: `http://127.0.0.1:${port}/` };
  const page = await browser.newPage();
  const result = await checkPage(page, broker, waits);
  await page.close();
  assert.equal(result.label, 'dead');
});
