// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

(() => {
    // Sent back with a mistake: go to it, it may be far down the page.
    document.querySelector('[aria-invalid="true"]')?.focus();

    const country = document.getElementById('country');
    const state = document.querySelector('#state[data-required-in]');
    if (country && state) {
        const star = document.createElement('span');
        star.className = 'text-error';
        star.textContent = ' *';
        state.labels[0].append(star);
        const sync = () => {
            state.required = country.value === state.dataset.requiredIn;
            star.hidden = !state.required;
        };
        country.addEventListener('change', sync);
        sync();
    }

    const dob = document.getElementById('date_of_birth');
    if (!dob) return;
    dob.max = new Date().toISOString().slice(0, 10);
    // A date that doesn't exist (31.11.2000) reads as "" to the form, so it
    // would be dropped silently: flag it instead.
    const check = () => dob.setCustomValidity(dob.validity.badInput ? t("That date doesn't exist (check the day against the month)") : '');
    dob.addEventListener('input', check);
    dob.addEventListener('change', check);
})();
