import * as adultReveal from '../lib/adultReveal';
adultReveal.install();

if (!HTMLFormElement.prototype.requestSubmit) {
    HTMLFormElement.prototype.requestSubmit = function(submitter) {
        if (submitter) {
            if (!(submitter instanceof HTMLElement) || submitter.type !== 'submit' || submitter.form !== this) {
                throw new TypeError('The specified element is not a submit button');
            }
            submitter.click();
            return;
        }
        submitter = document.createElement('input');
        submitter.type = 'submit';
        submitter.hidden = true;
        this.appendChild(submitter);
        submitter.click();
        this.removeChild(submitter);
    };
}

function showProgress() {
    const progress = document.getElementById('progress');
    progress.classList.remove('hidden');
}
function hideProgress() {
    const progress = document.getElementById('progress');
    progress.classList.add('hidden');
}
function updateDescription(val) {
    const existingDesc = document.querySelector('meta[name="description"]');
    
    if (!val || val.trim() === '') {
        if (existingDesc) {
            existingDesc.remove();
        }
        return;
    }
    
    const tempDiv = document.createElement('div');
    tempDiv.innerHTML = val;
    const newMeta = tempDiv.querySelector('meta[name="description"]');
    
    if (existingDesc && newMeta) {
        existingDesc.setAttribute('content', newMeta.getAttribute('content'));
    } else if (newMeta) {
        const titleTag = document.querySelector('title');
        if (titleTag) {
            titleTag.insertAdjacentElement('afterend', newMeta);
        }
    }
}

// Which hint the page keeps (lib/hint.js) is decided while the body is still
// hidden, and again after every async swap. This 'async' listener is registered
// before initAsyncView() on purpose: a view may call offerHint, and next to a
// fresh, not yet settled weaker block the offer would be refused, and that block
// may be hidden right after (the visit has shown a stronger kind): nothing shows.
try {
    // The listener first: should the first decision throw, later swaps are
    // still settled.
    window.addEventListener('async', () => settleHints(document));
    settleHints(document);
} catch (e) {
    // A hint too many is better than a page left hidden.
    console.error('settling hints failed', e);
}

// Unhide the body before anything that can fail at runtime — especially the
// umami chunk import below: it fetches a contenthash-named chunk that 404s
// when a stale cached layout.js survives a redeploy (Chrome tab discard →
// reload after long idle). If this module dies past this point the page is
// degraded but visible, not blank.
document.body.style.display = 'flex';
hideProgress();

if (window._umami) {
    try {
        const { eventDefaults, sessionData } = await import('../lib/trackContext');
        const umami = (await import('../lib/umami')).init(window, {
            ...window._umami,
            // Gin session cookie id, rendered in <head> before this script; the
            // tracker hashes it to a UUID and sends it as payload.id on every
            // pageview, event and identify, so Umami keys the session by it
            // (same value across anon → auth → Patreon → return).
            id: window._sessionID,
            defaultData: eventDefaults,
        });
        window.umami = umami;
        // Identify once, before any view-specific script tracks: the first
        // touch goes as session data, not on every event (docs/analytics.md).
        if (window._sessionID) {
            umami.identify(window._sessionID, sessionData());
        }
    } catch (e) {
        // Analytics chunk failed to load (stale bundle after deploy, flaky
        // network on wake). Never let analytics take the page down.
        console.error('umami init failed', e);
    }
}

window.progress = {
    show: showProgress,
    hide: hideProgress,
};

import {bindAsync} from '../lib/async';
import initTurnstileAction from '../lib/turnstileAction';
import { initDecodeDeclaration } from '../lib/player/decode-declaration';
import initAsyncView from '../lib/asyncView';
import loadAsyncView from '../lib/loadAsyncView';
import toast from '../lib/toast';
import { initDemoMenu } from '../lib/demoMenu';
import { settleHints } from '../lib/hint';

// Lang switcher: flip <html lang> synchronously on click — before the
// async-target fetch starts — so any client-side code reading
// `document.documentElement.lang` between click and response (e.g. view
// scripts re-initializing their i18n bundle) sees the new value. Capture
// phase so we beat the bindAsync click listener.
document.addEventListener('click', (e) => {
    const link = e.target.closest && e.target.closest('a[data-lang]');
    if (!link) return;
    const lang = link.getAttribute('data-lang');
    if (lang && document.documentElement.lang !== lang) {
        document.documentElement.lang = lang;
    }
}, true);
// The HEVC passthrough declaration (lib/player/decode-declaration.js): the
// `?passthrough=on|off` switch, the probe for a browser that takes part, and
// the submit hook that writes `decode` on a stream start. Before Turnstile,
// and it cannot throw: nothing in it may stop the two lines below.
initDecodeDeclaration(window, document);
initTurnstileAction();
// A click outside an open <details data-demo-menu> and Esc close it: the
// home page's demo menu, the rename/delete menus of /lib/collections, the
// library's menus (lib/demoMenu.js, which also keeps a panel inside the box
// that clips it). Here, once for every page, as main is swapped in from page
// to page.
initDemoMenu(window);
bindAsync({
    async fetch(f, url, fetchParams) {
        showProgress();
        fetchParams.headers['X-CSRF-TOKEN'] = window._CSRF;
        fetchParams.headers['X-SESSION-ID'] = window._sessionID;
        const res = await fetch(url, fetchParams);
        hideProgress();
        try {
            const u = new URL(res.url);
            if (u.searchParams.get('status') === 'success') {
                const msg = u.searchParams.get('message');
                if (msg) toast[u.searchParams.has('step_done') ? 'stepDone' : 'success'](msg);
            }
        } catch(e) { /* ignore URL parse errors */ }
        return res;
    },
    update(key, val) {
        if (key === 'title') document.querySelector('title').innerText = val;
        if (key === 'description') updateDescription(val);
        if (key === 'nav') {
            const nav = document.querySelector('nav');
            if (nav) loadAsyncView(nav, val);
        }
        if (key === 'footer') {
            const footer = document.getElementById('footer');
            if (footer) loadAsyncView(footer, val);
        }
        if (key === 'langsuggest') {
            // Re-render the language-suggest banner so its path-preserving
            // switch links follow async navigation (the banner lives outside
            // #main and would otherwise keep the entry page's URL).
            const ls = document.getElementById('lang-suggest');
            if (ls) loadAsyncView(ls, val);
        }
        if (key === 'salebanner') {
            // The sale strip (partials/sale_banner.html), also outside #main:
            // shown or not by the claims of this answer, so a member who has
            // just signed in loses it, in this answer's language and only
            // while the sale lasts.
            const s = document.getElementById('sale-strip');
            if (s) loadAsyncView(s, val);
        }
        if (key === 'guestmerged') {
            // "Your torrents moved into the account" (partials/guest_library/
            // merged.html), outside #main too: there when this answer's
            // request moved them, empty otherwise.
            const g = document.getElementById('guest-library-merged');
            if (g) loadAsyncView(g, val);
        }
        if (key === 'lang') {
            if (val && document.documentElement.lang !== val) {
                // Language changed via async nav. Sync <html lang> so the
                // next call to getLang() (lib/i18n.js) reads the new value.
                // Per-view i18n modules (lib/discover/i18n.js,
                // lib/player/i18n.js) observe this on their next init() call
                // — which fires on every async nav via av/asyncView — and
                // reload the new locale's message bundle.
                document.documentElement.lang = val;
            }
        }
    },
    fallback: {
        selector: 'main',
        layout: '{{ template "main" . }}',
    },
});
initAsyncView();