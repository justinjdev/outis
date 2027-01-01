// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Which Outis the plugin is connected to, and which tab belongs to which form.
// Firefox stops this script when it is idle, so what must last is not kept in
// variables:
//   storage.local    outis: the address of the connected Outis, nothing else
//   storage.session  form:ID: a company's form with the person's details
//                    tab:ID: the form a tab belongs to
//                    connecting: the address Firefox is asking about
// Messages are listed in docs/architecture.md.
(() => {
  const FORMAT = 1; // of what a sheet hands over (form-sheet.html)
  const KEEP = 60 * 60 * 1000; // details are forgotten after an hour
  const { local, session } = browser.storage;

  // Changes to what is kept run one after another, so that none undoes another.
  let last = Promise.resolve();
  const inTurn = (job) => {
    const done = last.then(job);
    last = done.catch(() => {});
    return done;
  };
  const get = async (area, key) => (await area.get(key))[key] ?? null;

  // Connecting. Firefox can't name a port in a permission, so it allows the
  // whole host, and the full address is compared on every message instead.
  const connected = async () => {
    const outis = await get(local, 'outis');
    return outis && await browser.permissions.contains({ origins: [outisHost(outis)] }) ? outis : null;
  };
  const register = async () => {
    const outis = await connected();
    if ((await browser.scripting.getRegisteredContentScripts({ ids: ['outis'] })).length) {
      await browser.scripting.unregisterContentScripts({ ids: ['outis'] });
    }
    if (outis) {
      await browser.scripting.registerContentScripts([{ id: 'outis', matches: [outisHost(outis)], js: ['outis-page.js'], runAt: 'document_idle' }]);
    }
    return outis;
  };
  const connect = async (origin) => {
    const host = outisHost(origin);
    if (!await browser.permissions.contains({ origins: [host] })) return false;
    const before = await get(local, 'outis');
    await local.set({ outis: origin });
    await session.remove('connecting');
    if (before && outisHost(before) !== host) await browser.permissions.remove({ origins: [outisHost(before)] });
    await register();
    for (const tab of await browser.tabs.query({ url: host })) {
      if (!tab.url || new URL(tab.url).origin !== origin) continue;
      // A tab that can't take the script gets it when it loads again.
      await browser.scripting.executeScript({ target: { tabId: tab.id }, files: ['outis-page.js'] }).catch(() => {});
    }
    return true;
  };

  // Forms and their tabs.
  const forget = async (formId) => {
    const tabs = Object.entries(await session.get(null)).filter(([key, value]) => key.startsWith('tab:') && value === formId);
    await session.remove([`form:${formId}`, ...tabs.map(([key]) => key)]);
    await browser.alarms.clear(formId);
  };
  // leave takes a tab from its form; the form goes with its last tab.
  const leave = async (tabId) => {
    const formId = await get(session, `tab:${tabId}`);
    if (!formId) return;
    await session.remove(`tab:${tabId}`);
    const others = Object.entries(await session.get(null)).some(([key, value]) => key.startsWith('tab:') && value === formId);
    if (!others) await forget(formId);
  };
  const formOf = async (tabId) => {
    const formId = await get(session, `tab:${tabId}`);
    const form = formId && await get(session, `form:${formId}`);
    if (!form) return null;
    if (Date.now() - form.opened < KEEP) return form;
    await forget(formId); // the computer slept through the alarm
    return null;
  };
  const open = async (given, outis, sheetTab) => {
    if (given?.format !== FORMAT) return { ok: false, problem: 'format' };
    if (outisPlace(given.url, given.expected, outis) === 'insecure') return { ok: false, problem: 'insecure' };
    const { format, sheet, broker, company, profile, person, url, expected, details } = given;
    await leave(sheetTab); // it may have been a form before it came back to Outis
    const id = crypto.randomUUID();
    const form = { id, format, sheet, broker, company, profile, person, url, expected, details, sheetTab, filled: false, opened: Date.now() };
    const tab = await browser.tabs.create({ url, openerTabId: sheetTab });
    await session.set({ [`form:${id}`]: form, [`tab:${tab.id}`]: id });
    await browser.alarms.create(id, { when: form.opened + KEEP });
    return { ok: true };
  };

  // Recording. The sheet sends its own "I sent it", and the form counts as
  // recorded only once the sheet, loaded again, says so. watch resolves to what
  // the sheet says, or to null if none shows up, as on a login page.
  const sheets = new Map(); // tab ID -> who waits for its sheet
  const watch = (form, tabId, loads) => new Promise((resolve) => {
    let timer = setTimeout(() => finish(null), 15000);
    const finish = (sheet) => {
      clearTimeout(timer);
      browser.tabs.onUpdated.removeListener(updated);
      sheets.delete(tabId);
      resolve(sheet);
    };
    const updated = (id, { status }) => {
      if (id !== tabId || status !== 'complete') return;
      loads -= 1;
      if (loads === 1) browser.tabs.update(tabId, { url: form.sheet }).catch(() => finish(null));
      if (loads > 0) return;
      clearTimeout(timer);
      timer = setTimeout(() => finish(null), 2000);
    };
    browser.tabs.onUpdated.addListener(updated);
    sheets.set(tabId, (msg) => { // null: no need to wait any more
      if (!msg) finish(null);
      else if (msg.broker === form.broker && msg.profile === form.profile) finish(msg);
    });
  });
  const record = async (formId) => {
    const form = await get(session, `form:${formId}`);
    if (!form) return { result: 'not-recorded' };
    const done = async (result) => {
      await inTurn(() => forget(formId));
      return result;
    };
    const already = (standing = '') => done({ result: 'already', standing });

    // Two pages load: the one Outis answers with, then the sheet.
    const shown = watch(form, form.sheetTab, 2);
    const answer = await browser.tabs.sendMessage(form.sheetTab, { type: 'record', broker: form.broker, profile: form.profile }).catch(() => null);
    if (answer?.submitting) {
      const sheet = await shown;
      if (sheet?.already || (sheet?.standing && !sheet.sent)) return already(sheet.standing);
      return sheet?.sent ? done({ result: 'recorded' }) : { result: 'not-recorded' };
    }
    sheets.get(form.sheetTab)?.(null); // or it would load the sheet into a tab used for something else
    if (answer?.settled) return already(answer.standing);

    // The sheet was closed or shows something else. A new one opens behind the
    // form, because there may be nothing left to record.
    const tab = await browser.tabs.create({ url: form.sheet, active: false });
    const sheet = await watch(form, tab.id, 1);
    if (sheet?.sent || sheet?.standing) {
      await browser.tabs.remove(tab.id);
      return already(sheet.standing);
    }
    await inTurn(async () => {
      const now = await get(session, `form:${formId}`);
      if (now) await session.set({ [`form:${formId}`]: { ...now, sheetTab: tab.id } });
    });
    await browser.tabs.update(tab.id, { active: true });
    return { result: 'sheet-reopened' };
  };
  const recording = new Map(); // a second press joins the first
  const recordOnce = (formId) => {
    if (!recording.has(formId)) recording.set(formId, record(formId).finally(() => recording.delete(formId)));
    return recording.get(formId);
  };

  const fromOutis = {
    sheet: (msg, outis, tabId) => { sheets.get(tabId)?.(msg); },
    open: (msg, outis, tabId) => inTurn(() => open(msg.form, outis, tabId)),
  };
  const fromPanel = {
    connect: (msg) => inTurn(async () => ({ ok: await connect(msg.origin) })),
    state: (msg) => inTurn(async () => ({ outis: await connected(), form: await formOf(msg.tabId) })),
    filled: (msg) => inTurn(async () => {
      const form = await get(session, `form:${msg.formId}`);
      if (form) await session.set({ [`form:${msg.formId}`]: { ...form, filled: true, report: msg.report } });
    }),
    sent: (msg) => recordOnce(msg.formId),
  };

  // Only the plugin's own panel has no tab. Anything else is a page, and a page
  // is listened to only at the exact address of the connected Outis.
  browser.runtime.onMessage.addListener(async (msg, sender) => {
    if (!sender.tab) return fromPanel[msg.type]?.(msg);
    const outis = await connected();
    const trusted = outis !== null && new URL(sender.url).origin === outis;
    if (msg.type === 'hello') return { connected: trusted };
    if (!trusted) return { ok: false, problem: 'not-connected' };
    return fromOutis[msg.type]?.(msg, outis, sender.tab.id);
  });

  browser.permissions.onAdded.addListener(({ origins = [] }) => inTurn(async () => {
    const origin = await get(session, 'connecting');
    if (origin && origins.includes(outisHost(origin))) await connect(origin);
  }));
  browser.runtime.onStartup.addListener(() => inTurn(register));
  browser.runtime.onInstalled.addListener(() => inTurn(register));

  browser.tabs.onCreated.addListener((tab) => inTurn(async () => {
    if (tab.openerTabId === undefined) return;
    const form = await formOf(tab.openerTabId);
    if (form) await session.set({ [`tab:${tab.id}`]: form.id });
  }));
  browser.tabs.onRemoved.addListener((tabId) => inTurn(() => leave(tabId)));
  browser.alarms.onAlarm.addListener(({ name }) => inTurn(() => forget(name)));
})();
