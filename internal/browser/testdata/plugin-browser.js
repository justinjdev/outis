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
    return { addListener: (f) => fns.push(f), fire: (...args) => Promise.all(fns.map((f) => f(...args))) };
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
  const b = {
    allowed: [], // what Firefox lets the plugin into
    scripts: [], ran: [], alarmsSet: {}, open: [], nextTab: 100,
    storage: { local: store(), session: store() },
    permissions: {
      onAdded: event(), onRemoved: event(),
      contains: async ({ origins }) => origins.every((o) => b.allowed.includes(o)),
      remove: async ({ origins }) => { b.allowed = b.allowed.filter((o) => !origins.includes(o)); return true; },
      request: async ({ origins }) => { b.allowed.push(...origins); return true; },
    },
    scripting: {
      getRegisteredContentScripts: async () => b.scripts,
      registerContentScripts: async (s) => {
        if (s.some((n) => b.scripts.some((o) => o.id === n.id))) throw new Error('already registered');
        b.scripts.push(...s);
      },
      unregisterContentScripts: async ({ ids }) => { b.scripts = b.scripts.filter((s) => !ids.includes(s.id)); },
      executeScript: async (what) => { b.ran.push(what); return [{}]; },
    },
    alarms: {
      onAlarm: event(),
      create: async (name, when) => { b.alarmsSet[name] = when; },
      clear: async (name) => delete b.alarmsSet[name],
    },
    tabs: {
      onCreated: event(), onRemoved: event(),
      create: async (tab) => { const t = { id: b.nextTab++, ...tab }; b.open.push(t); return t; },
      get: async (id) => { const t = b.open.find((t) => t.id === id); if (!t) throw new Error('no such tab'); return t; },
      query: async () => b.open,
      update: async (id, change) => Object.assign(await b.tabs.get(id), change),
      sendMessage: async (id, msg) => b.onTabMessage?.(id, msg),
    },
    runtime: { id: 'plugin', onMessage: event(), onStartup: event(), onInstalled: event() },
    // send is a message from a page at url in tab id, or from the panel without them.
    send: async (msg, url, id) => (await b.runtime.onMessage.fire(msg, url ? { id: 'plugin', url, frameId: 0, tab: { id, url } } : { id: 'plugin', url: 'moz-extension://plugin/panel.html' }))
      .find((answer) => answer !== undefined) ?? null,
    // stop is Firefox ending the background script; what it kept in variables is gone.
    stop: () => { for (const fns of events) fns.length = 0; },
  };
  b.runtime.sendMessage = async (msg) => b.send(msg, b.from, b.fromTab);
  return b;
};
