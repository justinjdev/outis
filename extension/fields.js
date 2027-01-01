// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Recognizes the fields of an opt-out form and fills in what it is sure of.
// It runs inside the company's page, apart from the page's own scripts, and
// says what it did without repeating any value.

(() => {
  const PERSON = /\b(agents?|representatives?|on behalf|relatives?|spouse|parents?|guardians?|child(ren)?|minors?|deceased|decedent|friends?|family members?|someone else|(an)?other persons?)\b/;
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

  // visible is whether a person can see the field, scrolling if need be. What
  // pages do to hide one: move it off the page, fade it, clip it or shrink it.
  function visible(e) {
    const view = e.ownerDocument.defaultView;
    const root = e.ownerDocument.documentElement;
    if (!e.checkVisibility({ visibilityProperty: true, checkVisibilityCSS: true }) || e.closest('[aria-hidden="true"]')) return false;
    let { left, right, top, bottom } = e.getBoundingClientRect();
    const large = () => right - left >= 20 && bottom - top >= 8;
    let opacity = 1;
    let fixed = false;
    for (let p = e; p; p = p.parentElement) {
      const style = view.getComputedStyle(p);
      opacity *= Number(style.opacity);
      if (opacity < 0.1 || style.clipPath !== 'none' || style.clip !== 'auto' || style.filter.includes('opacity')) return false;
      fixed ||= style.position === 'fixed';
      if (p === e || p === root || p === e.ownerDocument.body || style.overflow === 'visible') continue;
      const r = p.getBoundingClientRect();
      if (/auto|scroll/.test(style.overflow)) ({ left, right, top, bottom } = r); // the field can be scrolled to
      else [left, right, top, bottom] = [Math.max(left, r.left), Math.min(right, r.right), Math.max(top, r.top), Math.min(bottom, r.bottom)];
      if (!large()) return false;
    }
    if (!large()) return false;
    if (fixed) return right > 0 && bottom > 0 && left < view.innerWidth && top < view.innerHeight;
    return right + view.scrollX > 0 && bottom + view.scrollY > 0 && left + view.scrollX < Math.max(root.scrollWidth, root.clientWidth);
  }

  // covered is whether something else lies over the field, such as a cookie question.
  function covered(e) {
    const view = e.ownerDocument.defaultView;
    const { scrollX, scrollY } = view;
    e.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' });
    const r = e.getBoundingClientRect();
    const top = e.getRootNode().elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    view.scrollTo({ left: scrollX, top: scrollY, behavior: 'instant' });
    return top !== e && !e.contains(top) && top?.closest('label')?.control !== e;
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

  const textOf = (ids, doc) => (ids || '').split(/\s+/).filter(Boolean).map((id) => doc.getElementById(id)?.textContent || '').join(' ');
  const nameOf = (p) => `${p.getAttribute('aria-label') || ''} ${textOf(p.getAttribute('aria-labelledby'), p.ownerDocument)}`;

  // groupsOf is what the boxes around a field are called.
  function groupsOf(e) {
    let out = '';
    for (let p = e.parentElement; p; p = p.parentElement) {
      if (p.tagName === 'FIELDSET') out += ' ' + (p.querySelector(':scope > legend')?.textContent || '');
      if (p.getAttribute('role') === 'group') out += ' ' + nameOf(p);
    }
    return words(out);
  }

  // headingsOf is the headings a part of the page stands under, up to stop: the
  // nearest one before it and the larger ones before that, at every level.
  const HEADINGS = 'h1,h2,h3,h4,h5,h6,[role=heading],legend,strong,b';
  function headingsOf(e, stop) {
    let out = '';
    for (let p = e; p && p !== stop && p !== e.ownerDocument.body; p = p.parentElement) {
      if (p !== e) out += ' ' + nameOf(p);
      let rank = 9;
      for (let before = p.previousElementSibling; before; before = before.previousElementSibling) {
        if (before.matches('form') || before.querySelector('input:not([type=hidden]),select,textarea')) continue;
        const h = before.matches(HEADINGS) ? before : before.querySelector(HEADINGS);
        const size = h && (Number(h.tagName[1]) || 8);
        if (h && size < rank) { rank = size; out += ' ' + h.textContent; }
      }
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
    // Without a label the placeholder is what a person reads, unless it is only an example.
    const text = words(label || (/[\d@]/.test(e.placeholder || '') ? '' : e.placeholder));
    const attributes = [e.name, e.id, e.placeholder].map(words).filter(Boolean);
    const all = [text, ...attributes];
    if (secret(e, text)) return { reason: 'yours' };
    if (all.some((t) => AD_ID.test(t))) return { reason: 'advertising-id' };
    if (['checkbox', 'radio', 'range', 'color'].includes(e.type)) return { reason: 'choice' };
    if (e.type === 'search' || e.type === 'url' || PERSON.test(`${groupsOf(e)} ${headingsOf(e, e.form)}`) || WORKPLACE.test(groupsOf(e)) ||
      all.some((t) => PERSON.test(t) || WORKPLACE.test(t)) || THING.test(text)) return { reason: 'other' };
    const signs = new Set([read(text), ...attributes.map(read), AUTOCOMPLETE[autocomplete(e)],
      { email: 'email', tel: 'phone' }[e.type]].filter(Boolean));
    if (!text && attributes.some((t) => THING.test(t))) return { reason: 'other' };
    // What a person reads decides: autocomplete and type only confirm it.
    const kind = signs.size === 1 && (!text || read(text)) ? [...signs][0] : 'unclear';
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
      forms.push(digits.length === 11 ? digits.replace(/^1/, '') : digits, digits);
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
    ? e.value.replace(/\D/g, '').length >= 7 && value.replace(/\D/g, '').endsWith(e.value.replace(/\D/g, '').replace(/^1(?=\d{10}$)/, ''))
    : same(e.value, value);

  // A page often has a contact form, a newsletter, a search or a login besides
  // the opt-out form. The heading and the button say most about which is which.
  const OPT_OUT = /\b(opt ?(ing )?out|delet\w*|remov\w*|suppress\w*|do not (sell|share)|erasure|privacy (requests?|rights)|data (subject )?(access )?requests?)\b/;
  const SIGN_UP = /\b(subscribe|newsletter|sign up|log ?in|sign in|search)\b/;
  const CONTACT = /\b(contact us|get in touch|send (us )?(a )?message|get a quote|request a demo)\b/;
  // rank is how much form looks like the opt-out form, or null for another kind.
  function rank(form) {
    if (form.nodeType !== 1) return OPT_OUT.test(words(form.body?.textContent)) ? 1 : 0;
    if (form.getAttribute('role') === 'search' || form.querySelector('input[type=password]')) return null;
    const title = words([headingsOf(form, null), nameOf(form), form.id, form.getAttribute('class'),
      ...[...form.querySelectorAll('h1,h2,h3,h4,h5,h6,legend,button,[type=submit]')].map((e) => e.textContent || e.value)].join(' '));
    const text = words(form.textContent).replace(/\b(unsubscribe|opt ?out)( or (unsubscribe|opt ?out))? (at )?any ?time\b/g, '');
    const optOut = OPT_OUT.test(title) || OPT_OUT.test(text);
    if (!optOut && SIGN_UP.test(`${title} ${text}`)) return null;
    const other = (t) => SIGN_UP.test(t) || CONTACT.test(t);
    return 2 * OPT_OUT.test(title) + OPT_OUT.test(text) - 2 * other(title) - other(text);
  }
  // formOf is the form of a field. Without a <form> that is the whole page,
  // except for a small box with a button of its own, such as a newsletter.
  function formOf(e) {
    if (e.form) return e.form;
    for (let p = e.parentElement; p && p !== e.ownerDocument.body; p = p.parentElement) {
      if (p.querySelector('button,[type=submit]')) {
        return p.querySelectorAll('input,select,textarea').length <= 2 && rank(p) === null ? p : e.ownerDocument;
      }
    }
    return e.ownerDocument;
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
        const key = formOf(e);
        forms.set(key, [...(forms.get(key) || []), field]);
      }
    }
    let best = null;
    for (const [form, fields] of forms) {
      const fits = rank(form);
      if (fits === null) continue;
      fields.filter((f) => f.reason === 'yours').forEach((f) => leave(f, 'yours'));
      const known = fields.filter((f) => f.kind).length;
      if (!best || (known > 0) > (best.known > 0) || (known > 0) === (best.known > 0) && (fits > best.fits || fits === best.fits && known > best.known)) best = { known, fits, fields };
    }
    // A second name or email is someone else's, unless it only repeats the first.
    const had = new Set();
    for (const f of best ? best.fields : []) {
      if (!['full_name', 'first_name', 'last_name', 'email'].includes(f.kind)) continue;
      if (had.has(f.kind) && !/\b(confirm\w*|verify|repeat|re ?(enter|type)|again)\b/.test(words(`${f.label} ${f.e.name} ${f.e.id}`))) f.reason = 'unclear';
      had.add(f.kind);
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
      const entry = { field: f.kind, label: f.label, detail: detail.label };
      // A list is untouched while it shows its first or its preset line. A phone
      // field may hold only the pattern to type over.
      const empty = f.e.tagName === 'SELECT'
        ? f.e.selectedIndex <= 0 || f.e.selectedIndex === [...f.e.options].findIndex((o) => o.defaultSelected)
        : f.kind === 'phone' ? !/\d/.test(f.e.value) : f.e.value === '';
      if (holds(f.e, value, f.kind)) report.filled.push(entry);
      else if (!empty) leave(f, 'has-value');
      else if (!now) report.offered.push(entry);
      else if (covered(f.e)) leave(f, 'covered');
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
