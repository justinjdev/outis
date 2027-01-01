// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Recognizes the fields of an opt-out form and fills in what it is sure of.
// It runs inside the company's page, apart from the page's own scripts, and
// says what it did without repeating any value.

(() => {
  const PERSON = /\b(agents?|representatives?|on behalf|relatives?|spouse|parents?|guardians?)\b/;
  const WORKPLACE = /\b(company|business|employer|organi[sz]ation)\b/;
  const THING = new RegExp('\\b(urls?|links?|listings?|web ?site|references?|order|case number|request id|messages?|comments?|details' +
    '|description|subject|captcha|security code|user ?name|ip address|address (line )?2|apartment|apt|suite|unit' +
    '|previous|former|maiden|alias(es)?|nickname|other names?|alternate|secondary)\\b');
  const AD_ID = /\b(advertising ids?|ad ids?|maid|idfa|aaid|gaid|device ids?)\b/;
  const SECRET = /\b(ssn|social security|passport|driver'?s? licen[cs]e|national id|id number|card number|cvv)\b/;
  // the same as the assistant's rule in internal/browser/automation.go
  const SECRET_NAME = /^(otp|passcode|ssn|passport|national.?id|id.?number)$/i;
  const SECRET_AUTOCOMPLETE = /^(one-time-code|current-password|new-password|cc-.*)$/;

  const PLACES = [
    ['zip_code', /\b(zip|zip ?code|postal code|post ?code)\b/],
    ['country', /\bcountry\b/],
    ['state', /\b(state|province)\b/],
    ['city', /\b(city|town)\b/],
    ['address', /\b(address|street)\b/],
  ];
  const WORDS = [
    ['email', /\be ?mail\b/],
    ['phone', /\b(phone|telephone|mobile|cell)\b/],
    ['date_of_birth', /\b(date of birth|birth ?date|birthday|dob)\b/],
    ['full_name', /\b(first (and )?last name|full (legal )?name|legal name|your name)\b|^name$/],
    ['first_name', /\b(first ?name|given name|fname)\b/],
    ['middle_name', /\bmiddle (name|initial)\b/],
    ['last_name', /\b(last ?name|surname|family name|lname)\b/],
  ];
  const AUTOCOMPLETE = {
    'name': 'full_name', 'given-name': 'first_name', 'additional-name': 'middle_name', 'family-name': 'last_name', 'email': 'email',
    'tel': 'phone', 'tel-national': 'phone', 'street-address': 'address', 'address-line1': 'address', 'address-level2': 'city',
    'address-level1': 'state', 'postal-code': 'zip_code', 'country': 'country', 'country-name': 'country', 'bday': 'date_of_birth',
  };
  const AT_ONCE = ['full_name', 'first_name', 'last_name', 'email'];

  const STATES = Object.fromEntries(('AL Alabama|AK Alaska|AZ Arizona|AR Arkansas|CA California|CO Colorado|CT Connecticut|DE Delaware' +
    '|DC District of Columbia|FL Florida|GA Georgia|HI Hawaii|ID Idaho|IL Illinois|IN Indiana|IA Iowa|KS Kansas|KY Kentucky|LA Louisiana' +
    '|ME Maine|MD Maryland|MA Massachusetts|MI Michigan|MN Minnesota|MS Mississippi|MO Missouri|MT Montana|NE Nebraska|NV Nevada' +
    '|NH New Hampshire|NJ New Jersey|NM New Mexico|NY New York|NC North Carolina|ND North Dakota|OH Ohio|OK Oklahoma|OR Oregon' +
    '|PA Pennsylvania|RI Rhode Island|SC South Carolina|SD South Dakota|TN Tennessee|TX Texas|UT Utah|VT Vermont|VA Virginia' +
    '|WA Washington|WV West Virginia|WI Wisconsin|WY Wyoming').split('|').map((s) => [s.slice(0, 2), s.slice(3)]));

  // words makes "firstName_2" and "First name:" comparable.
  const words = (s) => (s || '').replace(/([a-z])([A-Z])/g, '$1 $2').replace(/[^\p{L}\p{N}']+/gu, ' ').trim().toLowerCase();
  const same = (a, b) => a.trim().toLowerCase() === b.trim().toLowerCase();

  function visible(e) {
    const box = e.getBoundingClientRect();
    const view = e.ownerDocument.defaultView;
    const root = e.ownerDocument.documentElement;
    if (box.width < 4 || box.height < 4 || box.right + view.scrollX <= 0 || box.bottom + view.scrollY <= 0 ||
      box.left + view.scrollX >= Math.max(root.scrollWidth, root.clientWidth)) return false;
    if (!e.checkVisibility({ opacityProperty: true, visibilityProperty: true, checkOpacity: true, checkVisibilityCSS: true })) return false;
    if (e.closest('[aria-hidden="true"]')) return false;
    for (let p = e.parentElement; p; p = p.parentElement) {
      const r = p.getBoundingClientRect();
      if ((r.width < 4 || r.height < 4) && view.getComputedStyle(p).overflow !== 'visible') return false;
    }
    return true;
  }

  function labelOf(e) {
    const text = (n) => {
      const copy = n.cloneNode(true);
      copy.querySelectorAll('input,select,textarea,button,script,style').forEach((c) => c.remove());
      return copy.textContent;
    };
    const ids = (e.getAttribute('aria-labelledby') || '').split(/\s+/).filter(Boolean);
    return ([...(e.labels || [])].map(text).join(' ').trim() || e.getAttribute('aria-label') ||
      ids.map((id) => e.ownerDocument.getElementById(id)).filter(Boolean).map(text).join(' ')).replace(/\s+/g, ' ').trim();
  }

  function groupsOf(e) {
    let out = '';
    for (let p = e.parentElement; p; p = p.parentElement) {
      if (p.tagName === 'FIELDSET') out += ' ' + (p.querySelector(':scope > legend')?.textContent || '');
      if (p.getAttribute('role') === 'group') out += ' ' + (p.getAttribute('aria-label') || '');
    }
    return words(out);
  }

  // read is the detail one text asks for: a name, '' for nothing known, or 'unclear'.
  function read(text) {
    const t = text.replace(/\b(required|optional)\b/g, '').trim();
    const found = WORDS.find(([, re]) => re.test(t));
    if (found) return found[0];
    const places = PLACES.filter(([, re]) => re.test(t));
    return places.length > 1 ? 'unclear' : places.length ? places[0][0] : '';
  }

  // Read from the attribute: Firefox hides values it doesn't fill in itself, such as one-time-code.
  const autocomplete = (e) => (e.getAttribute('autocomplete') || '').trim().toLowerCase().split(/\s+/).pop();
  const secret = (e, text) => ['password', 'file'].includes(e.type) || SECRET_AUTOCOMPLETE.test(autocomplete(e)) ||
    SECRET_NAME.test(e.name || e.id || '') || SECRET.test(text);

  // kindOf is the detail a field asks for, or the reason it is left alone.
  function kindOf(e, label) {
    const text = words(label);
    const attributes = [e.name, e.id, e.placeholder].map(words).filter(Boolean);
    const all = [text, ...attributes];
    if (secret(e, text)) return { reason: 'yours' };
    if (all.some((t) => AD_ID.test(t))) return { reason: 'advertising-id' };
    if (['checkbox', 'radio', 'range', 'color'].includes(e.type)) return { reason: 'choice' };
    if (e.type === 'search' || e.type === 'url' || PERSON.test(groupsOf(e)) || WORKPLACE.test(groupsOf(e)) ||
      all.some((t) => PERSON.test(t) || WORKPLACE.test(t)) || THING.test(text)) return { reason: 'other' };
    const signs = new Set([read(text), ...attributes.map(read), AUTOCOMPLETE[autocomplete(e)],
      { email: 'email', tel: 'phone' }[e.type]].filter(Boolean));
    if (!text && attributes.some((t) => THING.test(t))) return { reason: 'other' };
    const kind = signs.size === 1 ? [...signs][0] : 'unclear';
    if (e.tagName === 'SELECT' && !['state', 'country'].includes(kind)) return { reason: 'choice' };
    return kind === 'unclear' ? { reason: 'unclear' } : { kind };
  }

  function choose(select, detail, kind) {
    let names = [detail.value];
    let code = detail.code;
    if (kind === 'state') {
      code = Object.keys(STATES).find((c) => same(c, detail.value) || same(STATES[c], detail.value));
      if (code) names = [code, STATES[code]];
    } else if (code) {
      names.push(code, ...(code === 'US' ? ['USA', 'United States of America'] : []));
    }
    const options = [...select.options];
    return (options.find((o) => names.some((n) => same(n, o.value) || same(n, o.text))) ||
      (code && options.find((o) => o.text.split(/[^A-Za-z]+/).includes(code) && o.text.trim().length > 2)))?.value;
  }

  // fit is the detail as this field takes it, or the reason it can't.
  function fit(e, detail, kind) {
    if (e.tagName === 'SELECT') {
      const value = choose(e, detail, kind);
      return value === undefined ? { reason: 'choice' } : { value };
    }
    let forms = [detail.value];
    if (kind === 'phone') {
      const digits = detail.value.replace(/\D/g, '');
      forms.push(digits, digits.length === 11 ? digits.replace(/^1/, '') : digits);
    } else if (kind === 'state') {
      forms.push(Object.keys(STATES).find((c) => same(STATES[c], detail.value)) || detail.value);
    } else if (kind === 'date_of_birth' && e.type !== 'date') {
      const [y, m, d] = detail.value.split('-');
      const order = { 'mm/dd/yyyy': `${m}/${d}/${y}`, 'dd/mm/yyyy': `${d}/${m}/${y}` }[(e.placeholder || '').trim().toLowerCase()];
      if (!order) return { reason: 'unclear' };
      forms = [order];
    }
    const value = forms.find((v) => e.maxLength < 0 || v.length <= e.maxLength);
    return value === undefined ? { reason: 'too-long' } : { value };
  }

  function put(e, value) {
    const view = e.ownerDocument.defaultView;
    const type = { SELECT: 'HTMLSelectElement', TEXTAREA: 'HTMLTextAreaElement' }[e.tagName] || 'HTMLInputElement';
    Object.getOwnPropertyDescriptor(view[type].prototype, 'value').set.call(e, value); // past a framework's own setter
    for (const name of ['input', 'change', 'blur']) e.dispatchEvent(new view.Event(name, { bubbles: name !== 'blur' }));
  }

  const holds = (e, value, kind) => kind === 'phone'
    ? e.value !== '' && value.replace(/\D/g, '').endsWith(e.value.replace(/\D/g, '').replace(/^1(?=\d{10}$)/, ''))
    : same(e.value, value);

  // elsewhere reports a search, login or newsletter form beside the one wanted.
  function elsewhere(form, fields) {
    if (form.getAttribute('role') === 'search' || form.querySelector('input[type=password]')) return true;
    const text = words([form.textContent, form.id, form.getAttribute('class'), form.getAttribute('aria-label')].join(' '));
    return fields.length <= 2 && /\b(subscribe|newsletter|sign up|log ?in|search)\b/.test(text) &&
      !/\b(opt ?(ing )?out|unsubscribe|delet\w*|remov\w*)\b/.test(text);
  }

  // pages is the page and the frames in it that can be read, and how many can't.
  function pages(doc) {
    const out = { docs: [doc], closed: 0 };
    for (const frame of doc.querySelectorAll('iframe')) {
      if (!visible(frame) || /captcha|challenges\.cloudflare\.com/.test(frame.src)) continue;
      let inner = null;
      try { inner = frame.contentDocument; } catch { /* another site */ }
      if (!inner) { out.closed++; continue; }
      const deeper = pages(inner);
      out.docs.push(...deeper.docs);
      out.closed += deeper.closed;
    }
    return out;
  }

  globalThis.outisFill = async (doc, details, only = null) => {
    const { docs, closed } = pages(doc);
    const byField = Object.fromEntries(details.map((d) => [d.field, d]).reverse()); // the first of each counts
    const report = { filled: [], offered: [], left: [], frames: closed };
    const leave = (f, reason) => {
      if (!report.left.some((l) => l.label === f.label && l.reason === reason)) report.left.push({ label: f.label, reason });
    };

    const forms = new Map();
    for (const d of docs) {
      for (const e of d.querySelectorAll('input,select,textarea')) {
        if (['hidden', 'submit', 'button', 'reset', 'image'].includes(e.type) || e.disabled || e.readOnly || e.tabIndex < 0 || !visible(e)) continue;
        const label = labelOf(e);
        const field = {
          e, ...kindOf(e, label),
          label: (label || e.placeholder || e.name || 'A field without a name').slice(0, 80),
          required: e.required || e.getAttribute('aria-required') === 'true' || /\*|\brequired\b/i.test(label),
        };
        const key = e.form || d;
        forms.set(key, [...(forms.get(key) || []), field]);
      }
    }
    let best = null;
    for (const [form, fields] of forms) {
      if (form.nodeType === 1 && elsewhere(form, fields)) continue;
      fields.filter((f) => f.reason === 'yours').forEach((f) => leave(f, 'yours'));
      const known = fields.filter((f) => f.kind).length;
      if (!best || known > best.known) best = { known, fields };
    }

    const written = [];
    for (const f of best ? best.fields : []) {
      if (f.reason) { leave(f, f.reason); continue; }
      const now = only ? only.includes(f.kind) : f.kind !== 'date_of_birth' && (f.required || AT_ONCE.includes(f.kind));
      const detail = byField[f.kind];
      if (!detail) {
        if (now || f.required) leave(f, 'not-in-outis');
        continue;
      }
      const { value, reason } = fit(f.e, detail, f.kind);
      if (reason) { leave(f, reason); continue; }
      const entry = { field: f.kind, label: f.label };
      const empty = f.e.tagName === 'SELECT'
        ? f.e.selectedIndex <= Math.max(0, [...f.e.options].findIndex((o) => o.defaultSelected))
        : f.e.value === '';
      if (holds(f.e, value, f.kind)) report.filled.push(entry);
      else if (!empty) leave(f, 'has-value');
      else if (!now) report.offered.push(entry);
      else { put(f.e, value); written.push({ f, value, entry }); }
    }
    if (written.length) await new Promise((done) => setTimeout(done, 300)); // pages that rebuild their fields
    for (const { f, value, entry } of written) {
      if (f.e.isConnected && holds(f.e, value, f.kind)) report.filled.push(entry);
      else leave(f, 'did-not-stick');
    }
    return report;
  };
})();
