import loadAsyncView from "./loadAsyncView";
import { isActionForm, isBusy, markBusy, clearPress, countBusyPress } from "./actionBusy";
import { seedInitialEntry } from "./historySeed";
import { loginLocation } from "./auth/nextLocation";
import { leftToBrowser } from "./leftToBrowser";

if (!window.__popstateFilters) window.__popstateFilters = [];
export function addPopstateFilter(fn) {
    window.__popstateFilters.push(fn);
    return () => {
        const i = window.__popstateFilters.indexOf(fn);
        if (i >= 0) window.__popstateFilters.splice(i, 1);
    };
}

// A full navigation to href. location.assign() of the current document with
// only another fragment is a same-document fragment navigation -- nothing is
// requested, so the server never gets to answer -- hence the reload there,
// with the URL swapped in first so the fragment survives it.
function navigate(href) {
    const u = new URL(href, window.location.href);
    if (u.pathname + u.search === window.location.pathname + window.location.search) {
        history.replaceState(history.state, '', u.href);
        window.location.reload();
        return;
    }
    window.location.assign(u.href);
}

// A toast, or a line under the form inside a modal dialog (Discover's load
// cards): the dialog and its backdrop are painted over every toast.
function sayRefused(form, text) {
    if (!form?.closest?.('dialog[open]')) {
        window.toast?.error(text, 6000);
        return;
    }
    let line = form.nextElementSibling;
    if (!line?.matches('[data-refused]')) {
        line = document.createElement('p');
        line.className = 'text-sm text-error mt-3';
        line.setAttribute('role', 'alert');
        line.setAttribute('data-refused', '');
        form.after(line);
    }
    line.textContent = text;
}

async function asyncFetch(url, targetSelector, fetchParams, params, options) {
    let target;
    if (typeof targetSelector === 'string' || targetSelector instanceof String) {
        target = document.querySelector(targetSelector);
    } else if (targetSelector instanceof HTMLElement) {
        target = targetSelector;
    } else {
        throw `Wrong type of target ${targetSelector}`;
    }
    let layout;
    if (!target) {
        target = document.querySelector(params.fallback.selector);
        layout = params.fallback.layout;
    } else {
        layout = target.getAttribute('data-async-layout');
    }
    const updateHeaders = {};
    const updateFields = [];
    for (const an of target.getAttributeNames()) {
        if (an.startsWith('data-async-update-')) {
            const f = an.replace('data-async-update-', '');
            const key = 'X-Update-' + f;
            updateFields.push(f);
            updateHeaders[key] = target.getAttribute(an);
        }
    }
    if (!fetchParams) fetchParams = {};
    if (!fetchParams.headers) fetchParams.headers = {};
    // What comes back is put into the page and its scripts run, so it comes
    // from this site only: the browser refuses another one's address, and a
    // redirect to one, before anything is sent there. As with no network,
    // the page stays as it is.
    fetchParams.mode = 'same-origin';
    fetchParams.headers = Object.assign(fetchParams.headers, {
        'X-Requested-With': 'XMLHttpRequest',
        'X-Layout': layout,
        'X-Return-Url': window.location.pathname + window.location.search,
    }, updateHeaders);
    let fetchFunc = fetch;
    if (params.fetch) {
        const oldFetch = fetch;
        fetchFunc = function(url, fetchParams) {
            return params.fetch(oldFetch, url, fetchParams);
        }
    }
    const res = await fetchFunc(url, fetchParams);
    const text = await res.text();
    // An EMPTY 401 means the session is gone, or never existed: HasAuth aborts
    // with a bare status rather than a redirect on purpose, because following
    // a redirect inside fetch would splice the login page into whatever
    // element this navigation targeted. Nothing here can render an empty body
    // either -- swapping it in blanks the page, which is what clicking the
    // logo on the login form used to do. Hand the URL back to the browser and
    // let the server answer a real navigation with its redirect to /login.
    //
    // A 401 WITH a body is a different answer and must not be hijacked: the
    // admin login form replies 401 and renders itself again carrying "wrong
    // password". Reloading there would throw that message away and show a
    // blank form, so the emptiness -- not the status -- is what decides.
    if (res.status === 401 && text.trim() === '') {
        window.location.assign(url);
        return res;
    }
    // The SDK gave up on this request's expired session. It hands back either
    // the refresh call's own answer or, when it already believes there is no
    // session, the original 401 -- SuperTokens JSON either way, which must
    // never be swapped into the page (supertokens-website fetch.js doRequest).
    // A refresh that answered 401 means the session is gone: a navigation
    // goes to the login form, back to where it was headed. Anything else
    // (the sign-in service not answering, or no refresh tried at all) is the
    // server's to explain on a full navigation. A form keeps the page, and
    // what was typed in it, and says why instead. A background reload
    // (el.reload: status streams and the like) nobody asked for leaves the
    // page alone -- taking the tab away from a playing video over it would be
    // worse than the stale block; the next click explains.
    const fromRefresh = !!res.url && new URL(res.url).pathname === '/auth/session/refresh';
    const sessionJSON = res.status === 401 && (res.headers.get('Content-Type') || '').includes('application/json');
    if ((fromRefresh && !res.ok) || sessionJSON) {
        if (options?.background) return res;
        const ended = res.status === 401;
        const dest = new URL(url, window.location.href);
        if ((fetchParams.method || 'GET').toUpperCase() === 'GET') {
            navigate(fromRefresh && ended ? loginLocation(dest) : dest.href);
        } else {
            const i18n = await import('./auth/i18n');
            await i18n.init();
            window.toast?.error(i18n.t(ended ? 'auth.refresh.sessionEndedForm' : 'auth.refresh.unavailable'));
        }
        return res;
    }
    // 429 in JSON: a limiter turned this visitor away (web.RefuseTooMany). A
    // form keeps the page, a playing video and what was typed in it, and says
    // why; its file pickers are emptied, or the same file picked again would
    // fire no change. A GET (/magnet:) is loaded as a document, which the
    // server answers with the home page and the reason.
    if (res.status === 429 && (res.headers.get('Content-Type') || '').includes('application/json')) {
        if (options?.background) return res;
        if ((fetchParams.method || 'GET').toUpperCase() === 'GET') {
            navigate(url);
        } else {
            this?.querySelectorAll?.('input[type=file]').forEach((i) => { i.value = ''; });
            sayRefused(this, JSON.parse(text).error);
        }
        return res;
    }
    // 406: the page at this URL has no fragment by the name this block asked
    // for (services/template HTML) -- the block is another page's: a status
    // renewal that fired while a click was already taking the tab elsewhere,
    // a redirect to /ext/magnet, a document of its own. There is nothing to
    // swap in. What the viewer asked for is loaded as a document: a GET, or
    // the GET a POST was redirected to -- the POST is never sent again. A
    // background reload leaves the page alone, as above.
    if (res.status === 406) {
        const get = (fetchParams.method || 'GET').toUpperCase() === 'GET';
        if (!options?.background && (get || res.redirected)) navigate(res.url || url);
        return res;
    }
    const fragments = parseFragments(text);
    loadAsyncView(target, fragments.main ?? text, options);
    // A rendered page carries every fragment asked for, an empty one too
    // (services/template HTML). One that is missing means a bare error: what
    // it would replace, the navbar first of all, stays.
    for (const f of updateFields) {
        if (f in fragments) params.update(f, fragments[f]);
    }
    return res;
}

// Parse the AJAX response body into a {name: html} map.
// Wire format: a series of <template data-async-fragment="NAME">…</template>
// blocks, one per layout slot (main, title, description, nav, footer, lang…).
// See services/template/template.go HTML() for the producer side.
function parseFragments(text) {
    const out = {};
    const doc = new DOMParser().parseFromString(text, 'text/html');
    for (const tpl of doc.querySelectorAll('template[data-async-fragment]')) {
        out[tpl.getAttribute('data-async-fragment')] = tpl.innerHTML;
    }
    return out;
}

async function async(selector, params = {}, scope = null) {
    if (!scope) {
        scope = document;
        window.addEventListener('popstate', async function(e) {
            if (window.__popstateFilters.some(fn => fn(e))) return;
            if (e.state && e.state.targetSelector && e.state.url && e.state.layout && e.state.context && params.history && e.state.context === params.history.context) {
                await asyncFetch(
                    e.state.url,
                    e.state.targetSelector,
                    e.state.fetchParams,
                    params,
                );
            }
        });
        window.addEventListener('async', function(e) {
            async(selector, params, e.detail.target);
        });
    }
    const els = scope.querySelectorAll(selector);
    for (const el of els) {
        el.reload = function() {
            let {url, fetchParams} = params.fetchParams.call(el);
            return asyncFetch.call(el, url, el, fetchParams, params, {background: true});
        }
        // In case if reload was already invoked
        if (el.reloadResolve) {
            const res = await el.reload();
            el.reloadResolve(res);
        }
        if (!el.getAttribute('data-async-target')) continue;
        // Skip already-bound elements (e.g. on rebind after Preact render)
        if (el._asyncBound) continue;
        el._asyncBound = true;
        if (isActionForm(el)) el.addEventListener('click', countBusyPress);
        el.addEventListener(params.event, async function(e) {
            // A link opened in a new tab, downloaded, or already cancelled is
            // the browser's: not held, not stopped (lib/leftToBrowser.js).
            // A form's submit is taken whatever the keys, unless cancelled:
            // onsubmit="return confirm(...)" answered with "no".
            if (e.type === 'click' ? leftToBrowser(e, this) : e.defaultPrevented) return;
            e.preventDefault();
            e.stopPropagation();
            // A job-start button that is already working swallows the second
            // press (actionBusy.js). This runs HERE, where the request
            // actually begins, and not on the submit event: Turnstile
            // intercepts the first submit, fetches a token and re-submits the
            // form itself, and a button disabled on that first pass would
            // break its second one.
            if (isActionForm(this)) {
                // Turnstile marks an anonymous press busy before its check
                // (lib/turnstileAction.js) and re-submits the form with the
                // token: that second pass is the request itself, not a repeat.
                if (isBusy(this) && !this.dataset.turnstileReady) return false;
                markBusy(this);
            }
            // Read now: a swap during the request can move the press to a
            // form rendered anew (lib/loadAsyncView.js keepJobs, carryBusy).
            const press = this.dataset.busyPress;
            let history = true;
            if (el.getAttribute('data-async-push-state') && el.getAttribute('data-async-push-state') === 'false') {
                history = false;
            }
            // An in-place toggle (the watched mark, a rating): it reloads the
            // whole main content around the viewer, who stays where they are
            // -- no scroll-to-top of `data-async-scroll-top` targets -- and a
            // job running there goes on (lib/loadAsyncView.js keepJobs).
            const inPlace = el.getAttribute('data-async-no-scroll') === 'true';
            const options = { noScroll: inPlace, keepJobs: inPlace };
            const targetSelector = this.getAttribute('data-async-target');
            const target = document.querySelector(targetSelector);
            const layout = target?.getAttribute('data-async-layout'); // none: asyncFetch falls back to main
            let {url, fetchParams} = params.fetchParams.call(this);
            const push = function(url, fetchParams) {
                if (!history) return;
                window.history.pushState({
                    context: params.history.context,
                    url,
                    fetchParams,
                    targetSelector,
                    layout,
                }, '', url);
            }
            const self = this;
            const fetch = function() {
                return asyncFetch.call(self, url, targetSelector, fetchParams, params, options)
                    .then((res) => {
                        // Refused before a job existed (400: Turnstile, bad
                        // arguments, the job did not start): the answer is a
                        // card with no job log, so nothing else would ever
                        // release the button -- it stayed dead for the full
                        // BUSY_MAX_MS while the card said "try again".
                        if (isActionForm(self) && res && !res.ok) clearPress(self, press);
                        return res;
                    })
                    .catch((err) => {
                        // The job never started, so nothing will ever release
                        // the button: the request itself is the ending here.
                        if (isActionForm(self)) clearPress(self, press);
                        throw err;
                    });
            }
            params.history.wrap(fetch, push, url, fetchParams);
            return false;
        });
    }
}

function asyncForms(p = {}) {
    const params = Object.assign({
        event: 'submit',
        history: {
            context: 'forms',
            async wrap(fetch, push, url, fetchParams) {
                const res = await fetch();
                if (res.status === 200) {
                    const u = new URL(res.url);
                    push(u.pathname + u.search, {
                        headers: fetchParams.headers,
                    });
                }
            }
        },
        fetchParams() {
            let method = 'get';
            if (this.getAttribute('method')) {
                method = this.getAttribute('method').toLowerCase();
            }
            const formData = new FormData(this);
            switch (method) {
                case 'post':
                    return {url: this.action, fetchParams: {
                            method,
                            body: new FormData(this),
                        }
                    };
                case 'get':
                    const u = new URL(this.action);
                    for (const pair of formData.entries()) {
                        u.searchParams.set(pair[0], pair[1]);
                    }
                    return {url: u.toString(), fetchParams: {
                            method,
                        }
                    };
                default:
                    throw new Exception(`method ${method} not supported`);
            }
        },
    }, p);
    async('form', params);
}
function asyncLinks(p = {}) {
    const params = Object.assign({
        event: 'click',
        history: {
            context: 'links',
            async wrap(fetch, push, url, fetchParams) {
                push(url, fetchParams);
                return fetch();
            }
        },
        fetchParams() {
            const url = this.getAttribute('href');
            return {url};
        },
    }, p)
    // The entry the visit started on must be restorable too (historySeed.js).
    seedInitialEntry(window, document, params.history.context);
    async('a', params);
}

function asyncLayout(p = {}) {
    const params = Object.assign({
        fetchParams() {
            const url = window.location.href;
            return {url};
        },
    }, p)
    async('*[data-async-layout]', params);
}

export function rebindAsync(target) {
    window.dispatchEvent(new CustomEvent('async', { detail: { target } }));
}

export function bindAsync(params = {}) {
    asyncLinks(params);
    asyncForms(params);
    asyncLayout(params);
}
