// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// The panel under the toolbar button: connects to Outis, fills in the form in
// this tab, and records it. Text from pages is only ever set as text.
(async () => {
  const main = document.querySelector('main');
  const send = (msg) => browser.runtime.sendMessage(msg);

  const el = (tag, ...content) => {
    const e = document.createElement(tag);
    e.append(...content);
    return e;
  };
  const button = (text, press, { strong = false, name } = {}) => {
    const e = el('button', text);
    e.type = 'button';
    if (strong) e.className = 'main';
    if (name) e.setAttribute('aria-label', name);
    e.addEventListener('click', () => {
      for (const b of main.querySelectorAll('button')) b.disabled = true;
      press();
    });
    return e;
  };
  const row = (...buttons) => {
    const e = el('div', ...buttons);
    e.className = 'buttons';
    return e;
  };
  // A pressed button is gone afterwards, so the focus goes to the new text.
  const show = (...content) => {
    const had = main.contains(document.activeElement);
    main.replaceChildren(...content);
    if (had) main.focus();
  };

  const [tab] = await browser.tabs.query({ active: true, currentWindow: true });
  const run = async (what) => (await browser.scripting.executeScript({ target: { tabId: tab.id }, ...what }))[0]?.result;
  let { outis, form } = await send({ type: 'state', tabId: tab.id });

  // Filling in without a press needs access to all sites, and is on exactly while
  // Firefox gives it. Connecting to another Outis meanwhile adds no access of its
  // own, so turning it off can end the connection.
  const option = async (...said) => {
    const on = await outisAlone();
    const turn = on ? button('Turn off', async () => {
      await browser.permissions.remove({ origins: outisGiveBack(outis) });
      if (await browser.permissions.contains({ origins: [outisHost(outis)] })) await option(el('p', 'Turned off. Firefox has taken the access back.'));
      else connectTo(outis, 'Turned off. Firefox took back the access to your Outis too.');
    }) : button('Turn on', async () => {
      const allowed = await browser.permissions.request({ origins: outisEverywhere(outis) }); // first: Firefox asks only right after a click
      await option(el('p', allowed ? 'Turned on.' : 'Not turned on. The plugin works as before.'));
    });
    show(
      ...said,
      el('p', on ? 'Open a company on the Forms page and press Open and fill.' : 'Open a company on the Forms page and press Open with the plugin. On the form, press the Outis icon to fill it in.'),
      el('h2', on ? 'Forms fill in as they open' : 'Skip that last press?'),
      el('p', on
        ? 'Firefox gives the plugin access to all websites for this. It uses that only on the form you opened from Outis, and reads no other page.'
        : 'The plugin can fill in a form as soon as it opens. Firefox will ask you to allow access to all websites, because the forms are on hundreds of them. The plugin uses that only on the form you opened from Outis, and reads no other page.'),
      el('p', 'You still check and send each form yourself.'),
      row(turn),
    );
  };
  const connectTo = (origin, said = '') => {
    show(...(said ? [el('p', said)] : []), el('p', `Connect to the Outis at ${origin}?`), row(button('Connect', async () => {
      // Firefox asks only right after a click, and may close this panel for it.
      // background.js then finishes with the address noted here.
      browser.storage.session.set({ connecting: origin });
      const allowed = await browser.permissions.request({ origins: [outisHost(origin)] });
      if (!allowed) await browser.storage.session.remove('connecting');
      const ok = allowed && (await send({ type: 'connect', origin })).ok;
      if (!ok) {
        show(el('p', 'Not connected. Firefox needs your yes for this address.'));
        return;
      }
      outis = origin;
      await option(el('p', 'Connected.'));
    }, { strong: true })));
  };

  if (!form) {
    const isOutis = await run({ func: () => document.querySelector('meta[name="outis"]') !== null }).catch(() => false);
    const origin = isOutis ? new URL(tab.url).origin : '';
    if (isOutis && origin !== outis) connectTo(origin);
    else if (outis) await option(el('p', isOutis ? 'Connected.' : 'This tab is not a form you opened from Outis.'));
    else show(el('p', 'Open Outis in this tab and press this button again to connect.'));
    return;
  }

  const LEFT = {
    'yours': '', 'choice': '', 'other': 'not about you', 'unclear': 'unclear', 'has-value': 'already has text', 'too-long': 'yours is too long',
    'did-not-stick': 'the page emptied it', 'covered': 'something lies over it', 'not-in-outis': 'not saved in Outis', 'advertising-id': 'copy it from Outis if you want to give it',
  };
  const place = outisPlace(tab.url, form.expected, new URL(form.sheet).origin);
  const title = () => [el('h1', form.company), el('p', `For: ${form.person}`)];
  const list = (heading, items) => (items.length ? [el('h2', heading), el('ul', ...items)] : []);

  // What was given has Outis's name; the page may call it something else.
  const named = ({ detail, label }) => {
    const plain = (s) => s.toLowerCase().replace(/[^a-z]/g, '');
    return plain(label) === plain(detail) ? el('span', detail) : el('span', detail, el('small', label));
  };

  const fill = async (only = null) => {
    let report;
    try {
      await run({ files: ['fields.js'] });
      // The page may have changed since its address was checked.
      report = await run({
        func: (details, only, origin) => (location.origin === origin ? outisFill(document, details, only) : null),
        args: [form.details, only, new URL(tab.url).origin],
      });
    } catch { /* said below */ }
    if (!report) {
      show(...title(), el('p', 'Firefox does not let plugins into this page. Copy your details from Outis.'));
      return;
    }
    if (report.filled.length) {
      report.url = tab.url;
      form = { ...form, filled: true, report };
      await send({ type: 'filled', tabId: tab.id, formId: form.id, report });
    }
    filledIn(report);
  };

  const sent = async () => {
    show(...title(), el('p', 'Recording...'));
    const { result, standing } = await send({ type: 'sent', formId: form.id });
    if (result === 'recorded') show(...title(), el('p', 'Recorded in Outis.'));
    else if (result === 'already') show(...title(), el('p', 'Nothing new was recorded.'), ...(standing ? [el('p', `${standing}.`)] : []));
    else if (result === 'sheet-reopened') show(...title(), el('p', 'Press I sent it on the Outis page that just opened.'));
    else show(...title(), el('p', 'Not recorded. Check that you are logged in to Outis, then try again.'), row(button('I sent it', sent, { strong: true })));
  };

  const filledIn = ({ filled, offered, left, frames }) => {
    if (!filled.length && frames) {
      show(...title(), el('p', 'The form is in a frame that Firefox keeps closed to plugins. Copy your details from Outis.'));
      return;
    }
    if (!filled.length && !offered.length && !left.length) {
      show(...title(), el('p', 'No fields found here. If this page only leads to the form, go there and press the button again.'));
      return;
    }
    const seen = new Set();
    const offers = offered.filter(({ field }) => !seen.has(field) && seen.add(field));
    show(
      ...title(),
      ...list('Filled in', filled.map((f) => el('li', named(f)))),
      ...list('You do', left.map(({ label, reason }) => el('li', label, el('small', LEFT[reason] ?? '')))),
      ...list('It also has room for', offers.map((f) => el('li', named(f), button('Fill in', () => fill([f.field]), { name: `Fill in ${f.detail}` })))),
      el('p', 'Check it, then press the site\'s own send button.'),
      row(button('Fill this page', () => fill()), ...(form.filled ? [button('I sent it', sent, { strong: true })] : [])),
    );
  };

  if (place === 'insecure') {
    show(...title(), el('p', 'This page is not encrypted, so Outis won\'t fill it in.'));
  } else if (place === 'other') {
    const names = form.expected.map(({ origin }) => new URL(origin).host);
    const expected = names.find((name) => names.includes(`www.${name}`)) ?? names[0];
    const here = new URL(tab.url).host;
    show(
      ...title(),
      el('p', here === names[0] ? `This is another page on ${here} than Outis expected.` : `This page is on ${here}. Outis expected ${expected}.`),
      row(button('Fill in here anyway', () => fill()), ...(form.filled ? [button('I sent it', sent)] : [])),
    );
  } else if (!form.filled) {
    await fill();
  } else if (form.report.url === tab.url) {
    filledIn(form.report);
  } else {
    show(...title(), el('p', 'A new page of the form? Fill it in too. If you have sent the form, record it.'), row(button('Fill this page', () => fill()), button('I sent it', sent, { strong: true })));
  }
})();
