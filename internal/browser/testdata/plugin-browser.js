// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT
//
// A small stand-in for Firefox's `browser`, for the tests of extension/.
// It keeps what it was given and lets a test fire the events.
globalThis.standIn = () => {
  const events = [];
  const event = () => {
    const fns = [];
    events.push(fns);
    return { addListener: (f) => fns.push(f), removeListener: (f) => fns.splice(fns.indexOf(f) >>> 0, 1), fire: (...args) => Promise.all(fns.map((f) => f(...args))) };
  };
  const store = () => {
    const data = {};
    return {
      data,
      get: async (keys) => structuredClone(keys == null ? data : Object.fromEntries([keys].flat().filter((k) => k in data).map((k) => [k, data[k]]))),
      set: async (items) => { Object.assign(data, structuredClone(items)); },
      remove: async (keys) => { for (const k of [keys].flat()) delete data[k]; },
    };
  };
  // Firefox's patterns as far as the plugin uses them: one host, or every one.
  const covers = (url) => b.allowed.some((o) => o === url || (/^https?:\/\/\*\/\*$/.test(o) ? url.startsWith(o.split('*')[0]) : url.startsWith('http') && `${new URL(url).protocol}//${new URL(url).hostname}/*` === o));
  const b = {
    badges: {},
    action: Object.fromEntries(['setBadgeText', 'setTitle', 'setBadgeBackgroundColor', 'setBadgeTextColor'].map((name) => [name, async ({ tabId, ...what }) => { b.badges[tabId] = { ...b.badges[tabId], ...what }; }])),
    allowed: [], // what Firefox lets the plugin into
    scripts: [], ran: [], alarmsSet: {}, open: [], nextTab: 100,
    storage: { local: store(), session: store() },
    permissions: {
      onAdded: event(), onRemoved: event(),
      contains: async ({ origins }) => origins.every((o) => b.allowed.includes(o) || (!/\/\/\*\//.test(o) && covers(o))),
      remove: async ({ origins }) => { b.allowed = b.allowed.filter((o) => !origins.includes(o)); b.permissions.onRemoved.fire({ origins }); return true; },
      request: async ({ origins }) => {
        b.asked = origins;
        if (b.refuse) return false;
        if (await b.permissions.contains({ origins })) return true; // without noting them one by one
        b.allowed = [...new Set([...b.allowed, ...origins])];
        b.permissions.onAdded.fire({ origins });
        return true;
      },
    },
    scripting: {
      getRegisteredContentScripts: async () => b.scripts,
      registerContentScripts: async (s) => {
        if (s.some((n) => b.scripts.some((o) => o.id === n.id))) throw new Error('already registered');
        b.scripts.push(...s);
      },
      unregisterContentScripts: async ({ ids }) => { b.scripts = b.scripts.filter((s) => !ids.includes(s.id)); },
      executeScript: async (what) => {
        b.ran.push(what);
        if (b.closed) throw new Error('Missing host permission for the tab');
        const tab = b.open.find((t) => t.id === what.target.tabId);
        if (b.real && !b.panel && !covers(tab?.url ?? '')) throw new Error('Missing host permission for the tab');
        // With a panel open or `real`, the tab is this page and the scripts really run in it.
        if ((b.panel || b.real) && what.files) for (const f of what.files) (0, eval)(await (await fetch(`/extension/${f}`)).text());
        return [{ result: (b.panel || b.real) && what.func ? await (0, eval)(`(${what.func})`)(...structuredClone(what.args ?? [])) : undefined }];
      },
    },
    alarms: {
      onAlarm: event(),
      create: async (name, when) => { b.alarmsSet[name] = when; },
      clear: async (name) => delete b.alarmsSet[name],
    },
    tabs: {
      onCreated: event(), onRemoved: event(), onUpdated: event(),
      create: async (tab) => { const t = { id: b.nextTab++, ...tab }; b.open.push(t); b.tabs.onCreated.fire(t); return t; },
      get: async (id) => { const t = b.open.find((t) => t.id === id); if (!t) throw new Error('no such tab'); return covers(t.url) ? { ...t } : { ...t, url: undefined }; },
      query: async ({ active }) => (active ? [{ id: b.active, url: b.activeURL ?? location.href }] : b.open),
      remove: async (id) => { b.open = b.open.filter((t) => t.id !== id); },
      update: async (id, change) => { await b.tabs.get(id); return Object.assign(b.open.find((t) => t.id === id), change); },
      sendMessage: async (id, msg) => b.onTabMessage?.(id, msg),
    },
    runtime: { id: 'plugin', onMessage: event(), onStartup: event(), onInstalled: event() },
    // send is a message from a page at url in tab id, or from the panel without them.
    send: async (msg, url, id) => (await b.runtime.onMessage.fire(msg, url ? { id: 'plugin', url, frameId: 0, tab: { id, url } } : { id: 'plugin', url: 'moz-extension://plugin/panel.html' }))
      .find((answer) => answer !== undefined) ?? null,
    // stop is Firefox ending the background script; what it kept in variables is gone.
    stop: () => { for (const fns of events) fns.length = 0; },
  };
  // press is the toolbar button: the panel opens in a frame, over this page.
  b.press = async () => {
    b.panel?.remove();
    b.panel = document.createElement('iframe');
    b.panel.src = '/extension/panel.html';
    document.documentElement.append(b.panel);
    await b.settle();
  };
  b.settle = async (button) => {
    if (button) [...b.panel.contentDocument.querySelectorAll('button')].find((e) => (e.getAttribute('aria-label') ?? e.textContent) === button).click();
    for (let quiet = 0, before, tries = 0; quiet < 3; before = b.says()) {
      if (++tries > 40) throw new Error('the panel says nothing');
      await new Promise((done) => setTimeout(done, 100));
      quiet = before && before === b.says() ? quiet + 1 : 0;
    }
  };
  b.says = () => b.panel.contentDocument?.querySelector('main')?.innerText.trim() ?? '';
  b.runtime.sendMessage = async (msg) => b.send(msg, b.from, b.fromTab);
  return b;
};
