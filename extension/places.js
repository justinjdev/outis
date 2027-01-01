// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Is this page the company's form? The addresses come from Outis
// (internal/web/formplugin.go), and the rule here is formPlace.accepts in
// formplugin_test.go: change both.
(() => {
  const LOOPBACK = /^(localhost|127(\.\d+){3}|\[::1\])$/;
  const EVERYWHERE = ['https://*/*', 'http://localhost/*', 'http://127.0.0.1/*'];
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

  // What filling in by itself needs: every encrypted site, because the forms are
  // on hundreds of them, and this computer if Outis is here too, for trying it.
  globalThis.outisEverywhere = (outis) => (LOOPBACK.test(new URL(outis).hostname) ? EVERYWHERE : EVERYWHERE.slice(0, 1));
  // What to give back: all of it, also what an earlier Outis here needed.
  globalThis.outisGiveBack = (outis) => EVERYWHERE.filter((host) => host !== outisHost(outis));

  // Whether Firefox gives that access now. Nothing else says that the option is on.
  globalThis.outisAlone = () => browser.permissions.contains({ origins: EVERYWHERE.slice(0, 1) });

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
