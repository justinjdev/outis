// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

(() => {
    const sel = document.getElementById('mail_provider');
    const set = (id, v) => { const el = document.getElementById(id); if (el) el.value = v || ''; };
    sel.addEventListener('change', () => {
        const o = sel.selectedOptions[0].dataset;
        set('smtp_host', o.smtpHost); set('smtp_port', o.smtpPort);
        set('imap_host', o.imapHost); set('imap_port', o.imapPort);
        document.getElementById('mail_provider_note').textContent = o.note;
        const help = document.getElementById('mail_provider_help');
        help.href = o.help; help.hidden = !o.help;
        if (sel.value === 'custom' || sel.value === 'ses') document.getElementById('mail_server').open = true;
    });
    document.getElementById('mail_provider_help').hidden = !document.getElementById('mail_provider_help').getAttribute('href');
})();
