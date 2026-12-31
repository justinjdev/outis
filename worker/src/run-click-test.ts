import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { brokers } from './brokers.ts';
import { watchForUser, type ClickResult } from './click-test.ts';

const names = process.argv.slice(2);
const chosen = names.map((name) => {
  const broker = brokers.find((b) => b.name === name);
  if (!broker) throw new Error(`Unknown broker: ${name}`);
  return broker;
});
if (chosen.length === 0) throw new Error('Usage: npm run click-test -- TruePeopleSearch [more names]');

const testedAt = new Date().toISOString();
const outDir = join(import.meta.dirname, '..', 'results', `${testedAt.replace(/[:.]/g, '-')}-clicks`);
await mkdir(outDir, { recursive: true });

const browser = await chromium.launch({ headless: false });
const results: (ClickResult & { name: string })[] = [];
try {
  for (const broker of chosen) {
    console.log(`${broker.name}: click the human check. Do not fill in the form.`);
    const context = await browser.newContext({ acceptDownloads: false });
    const page = await context.newPage();
    await page.bringToFront();
    const result = await watchForUser(page, broker, { limitMs: 120_000, settleMs: 6000, pollMs: 500 });
    await page.screenshot({ path: join(outDir, `${broker.name.toLowerCase()}.png`), timeout: 5000 }).catch(() => {});
    await context.close();
    results.push({ name: broker.name, ...result });
    console.log(`${broker.name}: ${result.outcome}, check served ${result.checksServed} time(s), ${result.detail}`);
  }
} finally {
  await browser.close();
  await writeFile(join(outDir, 'results.json'), `${JSON.stringify({ testedAt, results }, null, 2)}\n`);
}
console.log(outDir);
