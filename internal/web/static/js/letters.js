// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// The Letters page: the send button counts the ticked letters, and a running
// send is followed until it ends. The page itself is English only.
(function () {
    'use strict';

    const $ = (id) => document.getElementById(id);
    const form = $('letters-form');
    const send = $('letters-send');

    function count() {
        const n = form.querySelectorAll('input[name="broker"]:checked').length;
        send.disabled = n === 0;
        send.textContent = n === 0 ? 'Tick a letter to send' : `Send ${n} letter${n === 1 ? '' : 's'}`;
    }
    if (send) {
        form.addEventListener('change', count);
        form.addEventListener('submit', () => { send.disabled = true; });
        // also after Back, when the browser restores the ticks
        window.addEventListener('pageshow', count);
    }

    $('letters-open')?.addEventListener('click', (e) => {
        const all = [...form.querySelectorAll('details')];
        const open = all.some((d) => !d.open);
        for (const d of all) d.open = open;
        e.target.textContent = open ? 'Close all' : 'Open all';
    });

    const running = $('letters-running');
    if (!running) return;
    const job = running.dataset.job;
    window.addEventListener('outis:job-update', ({detail}) => {
        if (detail.id !== job) return;
        if (detail.status !== 'running') {
            location.replace('/letters?job=' + encodeURIComponent(job));
            return;
        }
        $('letters-count').textContent = detail.stopping ? 'Stopping once the letter being sent is done.' : `${detail.sent + detail.failed} of ${detail.total} done`;
        $('letters-bar').style.width = detail.progress + '%';
    });
    $('letters-stop').addEventListener('click', () => fetch(`/api/job/${job}/cancel`, {method: 'POST'}));
    // app.js, which has the poll, loads after this script
    document.addEventListener('DOMContentLoaded', () => window.outisJobPoll.start(job));
})();
