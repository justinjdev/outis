// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Runs on the pages of the connected Outis. On the Forms page it hides the note on
// how to connect. On a company's sheet it shows its button and hands the form
// over (form-sheet.html, format 1).
(async () => {
  if (!document.querySelector('meta[name="outis"]') || globalThis.outisPage) return;
  globalThis.outisPage = true;
  const sheet = document.getElementById('outis-form');
  const button = document.getElementById('outis-fill');
  const note = document.getElementById('plugin-note');
  if (!note && !(sheet && button)) return;
  // Firefox allows every port of this host; only one of them is Outis.
  const hello = await browser.runtime.sendMessage({ type: 'hello' });
  if (!hello.connected) return;
  if (note) note.hidden = true;
  if (!sheet || !button) return;

  const { broker, company, profile, person, url } = sheet.dataset;
  const format = Number(sheet.dataset.format);
  // Outis comes back to the sheet with "already" when it had nothing to record.
  const standing = sheet.dataset.standing ?? '';
  browser.runtime.sendMessage({ type: 'sheet', broker, profile, sent: sheet.dataset.sent === 'true', already: new URLSearchParams(location.search).has('already'), standing });

  const say = (text) => {
    let note = document.getElementById('outis-says');
    if (!note && !text) return;
    if (!note) {
      note = document.createElement('p');
      note.id = 'outis-says';
      note.className = 'note mb-4';
      note.setAttribute('role', 'status');
      button.parentElement.after(note);
    }
    note.textContent = text;
    note.hidden = !text;
  };
  // Without access to all sites the form waits for a press of the toolbar button.
  const promise = (alone) => {
    hello.alone = alone;
    button.textContent = alone ? 'Open and fill' : 'Open with the plugin';
    say(alone ? '' : 'The form opens empty: press the Outis icon in the toolbar there to fill it in. To have forms fill in as they open, press the icon here.');
  };
  const PROBLEMS = {
    format: format > 1 ? 'The Outis plugin in Firefox is too old for this Outis. Update the plugin, then try again.' : 'This Outis is too old for its Firefox plugin. Update Outis, then try again.',
    insecure: 'This form is not encrypted, so the plugin won\'t fill it in.',
    'not-connected': 'The plugin is not connected to this Outis. Press its button in the toolbar.',
  };
  const details = () => [...document.querySelectorAll('.copy-field[data-field]')].map((e) => ({
    field: e.dataset.field,
    label: e.querySelector('.note').textContent,
    value: e.dataset.value,
    ...(e.dataset.code && { code: e.dataset.code }),
  }));

  // The plugin asks the sheet to press its own "I sent it". Answered first,
  // because the page is gone afterwards.
  browser.runtime.onMessage.addListener(async (msg) => {
    if (msg.type === 'alone') promise(msg.alone);
    if (msg.type !== 'record' || msg.broker !== broker || msg.profile !== profile) return undefined;
    const form = document.getElementById('outis-sent');
    if (!form) return { settled: true, standing };
    setTimeout(() => form.requestSubmit());
    return { submitting: true };
  });

  promise(hello.alone);
  button.hidden = false;
  button.addEventListener('click', async (event) => {
    if (!event.isTrusted) return; // a person's click, not a script's
    let answer;
    try {
      answer = await browser.runtime.sendMessage({
        type: 'open',
        form: {
          format, broker, company, profile, person, url,
          sheet: `${location.origin}/forms/${encodeURIComponent(broker)}?profile=${encodeURIComponent(profile)}`,
          expected: JSON.parse(sheet.dataset.expected),
          details: details(),
        },
      });
    } catch {
      say('The plugin did not answer. Load this page again, then try once more.');
      return;
    }
    if (answer.ok) promise(hello.alone);
    else say(PROBLEMS[answer.problem]);
  });
})();
