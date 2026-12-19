// Local zone on purpose: each date is a moment (a charge, an end of access),
// and the user's day is the browser's. Year only beyond half a year.
export function formatLocalDate(iso, lang, withTime, now = Date.now()) {
    const d = new Date(iso);
    if (isNaN(d)) return null;
    const year = Math.abs(d - now) > 182 * 864e5;
    return new Intl.DateTimeFormat(lang || undefined, {
        day: 'numeric', month: 'long',
        ...(year ? { year: 'numeric' } : {}),
        ...(withTime ? { hour: 'numeric', minute: '2-digit' } : {}),
    }).format(d);
}

// Rewrites the server's UTC ISO text of every <time data-localize-date>
// (services/web.LocalTimeHTML) in the browser's zone and the page's language.
// A datetime that does not parse keeps its ISO text.
export function localizeDates(root) {
    for (const el of root.querySelectorAll('time[data-localize-date]')) {
        const text = formatLocalDate(el.getAttribute('datetime'), document.documentElement.lang,
            el.dataset.localizeDate === 'datetime');
        if (text !== null) el.textContent = text;
    }
}
