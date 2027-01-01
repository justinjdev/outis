// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Is this page the company's form? The addresses come from Outis
// (internal/web/formplugin.go), and the rule here is formPlace.accepts in
// formplugin_test.go: change both.
(() => {
  const LOOPBACK = /^(localhost|127(\.\d+){3}|\[::1\])$/;
  const decoded = (text) => {
    try { return decodeURIComponent(text); } catch { return text; }
  };
  // The listed path or one below it: /A also means /A/ and /A/b, not /AB.
  const below = (got, want) => {
    got = decoded(got).replace(/\/$/, '');
    want = want.replace(/\/$/, '');
    return !got.split('/').includes('..') && (got === want || got.startsWith(`${want}/`));
  };

  // What Firefox can allow for an address: its host, on every port.
  globalThis.outisHost = (origin) => {
    const { protocol, hostname } = new URL(origin);
    return `${protocol}//${hostname}/*`;
  };

  // "expected", "other" or "insecure". Plain HTTP is only for trying forms on
  // this computer: both Outis and the form must be here.
  globalThis.outisPlace = (url, expected, outis) => {
    let page;
    try { page = new URL(url); } catch { return 'insecure'; }
    const here = page.protocol === 'http:' && LOOPBACK.test(page.hostname) && LOOPBACK.test(new URL(outis).hostname);
    if (page.protocol !== 'https:' && !here) return 'insecure';
    return expected.some((place) => place.origin === page.origin
      && below(page.pathname, place.path ?? '')
      && (!place.route || below(page.hash.slice(1), place.route))
      && Object.entries(place.query ?? {}).every(([name, value]) => page.searchParams.get(name) === value)) ? 'expected' : 'other';
  };
})();
