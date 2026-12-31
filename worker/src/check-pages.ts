import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { brokers, type Broker } from './brokers.ts';
import { checkPage } from './check-page.ts';
import type { Label, Verdict } from './classify.ts';

const CONCURRENCY = 6;

interface Row extends Verdict {
  name: string;
  kind: Broker['kind'];
}

const checkedAt = new Date().toISOString();
const outDir = join(import.meta.dirname, '..', 'results', checkedAt.replace(/[:.]/g, '-'));
await mkdir(outDir, { recursive: true });

const browser = await chromium.launch({ headless: false });
const context = await browser.newContext({ acceptDownloads: false });
const rows: Row[] = [];
const queue = [...brokers];

async function work(): Promise<void> {
  for (let broker = queue.shift(); broker; broker = queue.shift()) {
    const page = await context.newPage();
    const verdict = await checkPage(page, broker);
    const file = `${broker.name.toLowerCase().replace(/[^a-z0-9]+/g, '-')}.png`;
    await page.screenshot({ path: join(outDir, file), timeout: 5000 }).catch(() => {});
    await page.close();
    rows.push({ name: broker.name, kind: broker.kind, ...verdict });
  }
}

try {
  await Promise.all(Array.from({ length: CONCURRENCY }, work));
} finally {
  await browser.close();
}

const order: Label[] = ['ok', 'drifted', 'challenge', 'blocked', 'dead', 'error'];
rows.sort((a, b) => a.kind.localeCompare(b.kind) || order.indexOf(a.label) - order.indexOf(b.label) || a.name.localeCompare(b.name));
await writeFile(join(outDir, 'results.json'), `${JSON.stringify({ checkedAt, rows }, null, 2)}\n`);

for (const row of rows) console.log([row.kind, row.label, row.name, row.detail].join(' | '));
for (const kind of ['form', 'manual'] as const) {
  const of = rows.filter((row) => row.kind === kind);
  console.log(`${kind}: ${order.map((l) => `${l} ${of.filter((r) => r.label === l).length}`).join(', ')}, total ${of.length}`);
}
console.log(outDir);
