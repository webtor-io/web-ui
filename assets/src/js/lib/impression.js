// Impression events from markup, the way click events already are.
//
// Clicks ride on data-umami-event and Umami wires them itself; there is no
// equivalent for "this offer was rendered", which is why several surfaces had
// clicks and no denominator. An element declares
//
//     data-umami-impression="release-sub-seen"
//     data-umami-impression-source="resource_banner"
//
// and every data-umami-impression-* attribute becomes a property. A module
// that owns the fragment calls trackImpressions(root) after render.
//
// Deduped per page load on (event, props): async islands re-render on every
// action (subscribe flips the banner), and a re-render is not a second
// impression. A genuinely different offer — another source, another id —
// has different props and counts.
//
// A block the arbiter of hints has hidden ([data-hint-hidden] on itself or an
// ancestor, lib/hint.js) was not seen: whatever its scope, it is neither counted
// nor remembered.
//
// Retention blocks add data-impression-scope="visit" (not a property of the
// event). Such a block counts once per visit: the key 'imp:' + impressionKey
// goes to sessionStorage, so a new page load in the same tab does not count it
// again. "Visit" is the tab's sessionStorage; a new tab counts afresh, and it
// is not Umami's visit_id. A block with the attribute `hidden`, on itself or an
// ancestor, is neither counted nor remembered, so the same call after it is
// shown counts it. Only the attribute counts: the Tailwind class `hidden` or
// CSS display:none are not seen, so a candidate waiting to be shown keeps the
// attribute or sits in a <template>. Without a usable sessionStorage (any
// exception on access) the block falls back to once per page load.

const PREFIX = 'umamiImpression';

export function impressionFromDataset(dataset) {
    const name = dataset[PREFIX];
    const props = {};
    for (const [k, v] of Object.entries(dataset)) {
        if (k === PREFIX || !k.startsWith(PREFIX)) continue;
        const rest = k.slice(PREFIX.length);
        props[rest.charAt(0).toLowerCase() + rest.slice(1)] = v;
    }
    return { name, props };
}

export function impressionKey(name, props) {
    return name + '|' + Object.keys(props).sort().map((k) => k + '=' + props[k]).join('&');
}

const seen = new Set();

// True when this visit has already counted the key; otherwise remembers it.
// Any storage failure means "no storage": not seen.
function visitSeen(key) {
    try {
        const s = globalThis.sessionStorage;
        if (s.getItem(key) !== null) return true;
        s.setItem(key, '1');
    } catch { /* no storage: once per page load, by the registry */ }
    return false;
}

export function trackImpressions(root, umami = (typeof window !== 'undefined' ? window.umami : undefined), registry = seen) {
    if (!root || !umami) return 0;
    const els = [];
    if (root.matches && root.matches('[data-umami-impression]')) els.push(root);
    if (root.querySelectorAll) els.push(...root.querySelectorAll('[data-umami-impression]'));
    let sent = 0;
    for (const el of els) {
        if (el.closest?.('[data-hint-hidden]')) continue;
        const { name, props } = impressionFromDataset(el.dataset);
        if (!name) continue;
        const visit = el.dataset.impressionScope === 'visit';
        if (visit && el.closest?.('[hidden]')) continue;
        const key = impressionKey(name, props);
        if (registry.has(key)) continue;
        registry.add(key);
        if (visit && visitSeen('imp:' + key)) continue;
        umami.track(name, props);
        sent++;
    }
    return sent;
}
