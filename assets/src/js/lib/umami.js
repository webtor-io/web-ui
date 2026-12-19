import { leftToBrowser } from './leftToBrowser';

export function init(window, config) {
    const {
        screen: { width, height },
        navigator: { language },
        location,
        localStorage,
        document,
        history,
    } = window;
    const { hostname, href } = location;
    let { referrer } = document;

    if (config.referrer) {
        referrer = config.referrer;
    }

    const _data = 'data-';
    const website = config.website_id;
    const hostUrl = config.host_url;
    const tag = config.tag;
    const autoTrack = config.auto_track !== false;
    const excludeSearch = config.exclude_search === true;
    const domain = config.domains || '';
    const domains = domain.split(',').map(n => n.trim());
    const host = hostUrl;
    const endpoint = `${host.replace(/\/$/, '')}/api/send`;
    const screen = `${width}x${height}`;
    const eventRegex = /data-umami-event-([\w-_]+)/;
    const eventNameAttribute = _data + 'umami-event';
    const delayDuration = 300;

    /* Helper functions */

    const encode = str => {
        if (!str) {
            return undefined;
        }

        try {
            const result = decodeURI(str);

            if (result !== str) {
                return result;
            }
        } catch (e) {
            return str;
        }

        return encodeURI(str);
    };

    // A magnet page's address is the magnet, trackers included, and a
    // private tracker's passkey is part of a tracker URL: GET /magnet:?…,
    // the same through the browser's magnet: handler (manifest "/%s", the
    // whole magnet encoded into the path) and the extension's
    // /ext/magnet?url=<magnet>. The report confirmation page is one more:
    // its t= confirms the report. Umami gets such a page as its bare path;
    // every other page keeps its query (UTM and the like).
    // The login page is one more when a magnet asked to sign in first: its
    // return-url is that magnet page. It keeps the rest of its query (from).
    // Any other page drops own=, the token a link's load signs for the
    // session (/<hash>?own=…): the async path pushes it into the address
    // before the server's 302 drops it.
    // A gift page (/gift/<code>) is its bare /gift, query dropped too: the
    // code is the gift, whoever reads it can redeem it.
    const giftPage = /^((?:\/[a-z]{2})?\/gift)\/[^?#]+/i;
    const magnetPage = /^((?:\/[a-z]{2})?\/)(magnet(?::|%3a)|(?:ext\/magnet|support\/confirm)(?=[?#]|$))/i;
    const loginPage = /^((?:\/[a-z]{2})?\/login)\?([^#]*)/i;
    const dropParam = (path, query, name) => {
        const q = new URLSearchParams(query);
        if (!q.has(name)) return null;
        q.delete(name);
        const s = q.toString();
        return path + (s ? '?' + s : '');
    };
    const dropMagnet = path => {
        const g = giftPage.exec(path);
        if (g) return g[1];
        const l = loginPage.exec(path);
        if (l) return dropParam(l[1], l[2], 'return-url') ?? path;
        const m = magnetPage.exec(path);
        if (!m) {
            const i = path.indexOf('?');
            return i < 0 ? path : dropParam(path.slice(0, i), path.slice(i + 1), 'own') ?? path;
        }
        return m[1] + (/^magnet/i.test(m[2]) ? 'magnet:' : m[2].toLowerCase());
    };
    // The same for a whole URL: the referrer.
    const dropMagnetHref = href => {
        try {
            const u = new URL(href);
            const path = u.pathname + u.search;
            const dropped = dropMagnet(path);
            if (dropped !== path) return u.origin + dropped;
        } catch (e) {
            /* not a URL: as it was */
        }
        return href;
    };

    const parseURL = url => {
        try {
            const { pathname, search } = new URL(url);
            url = pathname + search;
        } catch (e) {
            /* empty */
        }
        url = dropMagnet(url);
        return excludeSearch ? url.split('?')[0] : url;
    };

    const getPayload = () => ({
        website,
        hostname,
        screen,
        language,
        title: encode(title),
        url: encode(currentUrl),
        referrer: encode(currentRef),
        tag: tag ? tag : undefined,
        // Same id on pageviews, events and identify, like the upstream
        // tracker: Umami keys the session by payload.id when present, else by
        // ip+UA+month — without it session_data and events land in two
        // different sessions.
        id: identity || undefined,
    });

    /* Event handlers */

    const handlePush = (state, title, url) => {
        if (!url) return;

        currentRef = currentUrl;
        currentUrl = parseURL(url.toString());

        if (currentUrl !== currentRef) {
            setTimeout(track, delayDuration);
        }
    };

    const handlePathChanges = () => {
        const hook = (_this, method, callback) => {
            const orig = _this[method];

            return (...args) => {
                callback.apply(null, args);

                return orig.apply(_this, args);
            };
        };

        history.pushState = hook(history, 'pushState', handlePush);
        history.replaceState = hook(history, 'replaceState', handlePush);
    };

    const handleTitleChanges = () => {
        const observer = new MutationObserver(([entry]) => {
            title = entry && entry.target ? entry.target.text : undefined;
        });

        const node = document.querySelector('head > title');

        if (node) {
            observer.observe(node, {
                subtree: true,
                characterData: true,
                childList: true,
            });
        }
    };

    const handleClicks = () => {
        document.addEventListener(
            'click',
            async e => {
                const isSpecialTag = tagName => ['BUTTON', 'A', 'LABEL'].includes(tagName);

                const trackElement = async el => {
                    const attr = el.getAttribute.bind(el);
                    const eventName = attr(eventNameAttribute);

                    if (eventName) {
                        const eventData = {};

                        el.getAttributeNames().forEach(name => {
                            const match = name.match(eventRegex);

                            if (match) {
                                eventData[match[1]] = attr(name);
                            }
                        });

                        return track(eventName, eventData);
                    }
                };

                const findParentTag = (rootElem, maxSearchDepth) => {
                    let currentElement = rootElem;
                    for (let i = 0; i < maxSearchDepth; i++) {
                        if (isSpecialTag(currentElement.tagName)) {
                            return currentElement;
                        }
                        currentElement = currentElement.parentElement;
                        if (!currentElement) {
                            return null;
                        }
                    }
                };

                const el = e.target;
                const parentElement = isSpecialTag(el.tagName) ? el : findParentTag(el, 10);

                if (parentElement) {
                    const { href } = parentElement;
                    const eventName = parentElement.getAttribute(eventNameAttribute);

                    if (eventName) {
                        if (parentElement.tagName === 'A') {
                            // A new tab, a download, another frame: the
                            // browser's, as for lib/async.js.
                            const external = leftToBrowser(e, parentElement);
                            // Links whose navigation is handled elsewhere:
                            // in-page anchors (browser scroll) and async-nav
                            // links (bindAsync fetches on the same click).
                            // Blocking them would swallow the navigation, so
                            // track without preventDefault.
                            const selfNavigating =
                                (parentElement.getAttribute('href') || '').startsWith('#') ||
                                parentElement.hasAttribute('data-async-target');

                            if (eventName && href) {
                                if (external || selfNavigating) {
                                    return trackElement(parentElement);
                                }
                                // Plain internal link: hold navigation until
                                // the event is sent, but never let a slow or
                                // blocked analytics endpoint keep the click
                                // dead — navigate after a short grace period
                                // no matter what.
                                e.preventDefault();
                                let navigated = false;
                                const navigate = () => {
                                    if (navigated) return;
                                    navigated = true;
                                    location.href = href;
                                };
                                const fallback = setTimeout(navigate, 1000);
                                return trackElement(parentElement).then(
                                    () => { clearTimeout(fallback); navigate(); },
                                    () => { clearTimeout(fallback); navigate(); },
                                );
                            }
                        } else if (parentElement.tagName === 'BUTTON') {
                            return trackElement(parentElement);
                        } else if (parentElement.tagName === 'LABEL') {
                            return trackElement(parentElement);
                        }
                    }
                } else {
                    return trackElement(el);
                }
            },
            true,
        );
    };

    /* Tracking functions */

    const trackingDisabled = () =>
        !website ||
        (localStorage && localStorage.getItem('umami.disabled')) ||
        (domain && !domains.includes(hostname));

    const send = async (payload, type = 'event') => {
        if (trackingDisabled()) return;

        const headers = {
            'Content-Type': 'application/json',
        };

        if (typeof cache !== 'undefined') {
            headers['x-umami-cache'] = cache;
        }

        try {
            const sentFor = identity;
            const res = await fetch(endpoint, {
                method: 'POST',
                body: JSON.stringify({ type, payload }),
                headers,
            });
            // Umami 3 answers { cache, sessionId, visitId } (bots: { beep }).
            // The token carries sessionId + visitId: with it the server skips
            // the session lookup and keeps the 30-minute visit; without it
            // every hit re-creates the session and the visit becomes the
            // hour bucket.
            const data = await res.json();
            // Only the identity this hit was sent for may keep its token: a
            // reply that lands after identify() switched sessions would put
            // the old session's token in front of the new id.
            if (data && identity === sentFor) cache = data.cache;

            return data;
        } catch (e) {
            /* empty */
        }
    };

    const init = () => {
        if (!initialized) {
            track();
            handlePathChanges();
            handleTitleChanges();
            handleClicks();
            initialized = true;
        }
    };

    const resolveDefaults = () => {
        try {
            const d = config.defaultData;
            if (typeof d === 'function') return d() || {};
            if (d && typeof d === 'object') return d;
        } catch (e) { /* ignore */ }
        return {};
    };

    const mergeData = data => {
        const defaults = resolveDefaults();
        if (data && typeof data === 'object') return { ...defaults, ...data };
        return Object.keys(defaults).length ? defaults : undefined;
    };

    const track = async (obj, data) => {
        await identityReady;
        if (typeof obj === 'string') {
            return send({
                ...getPayload(),
                name: obj,
                data: mergeData(data),
            });
        } else if (typeof obj === 'object') {
            return send(obj);
        } else if (typeof obj === 'function') {
            return send(obj(getPayload()));
        }
        return send(getPayload());
    };

    // UUID v5 (SHA-1, URL namespace) of `name`. We hash whatever raw id the
    // caller passes (server session cookie value, supertokens userId, anything)
    // into a 36-char UUID before handing it to Umami: the server-side validator
    // silently rejects anything that doesn't match the UUID format and falls
    // back to its own anonymous cookie id, which is what masked our anon→paid
    // attribution for months. Stable: same raw id → same UUID forever.
    const NAMESPACE_URL = new Uint8Array([
        0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1,
        0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8,
    ]);
    const uuidV5 = async name => {
        if (!name || !window.crypto || !window.crypto.subtle) return null;
        const nameBytes = new TextEncoder().encode(name);
        const buf = new Uint8Array(NAMESPACE_URL.length + nameBytes.length);
        buf.set(NAMESPACE_URL, 0);
        buf.set(nameBytes, NAMESPACE_URL.length);
        const d = new Uint8Array(await window.crypto.subtle.digest('SHA-1', buf));
        d[6] = (d[6] & 0x0f) | 0x50; // version 5
        d[8] = (d[8] & 0x3f) | 0x80; // RFC 4122 variant
        const hex = Array.from(d.slice(0, 16)).map(b => b.toString(16).padStart(2, '0')).join('');
        return hex.slice(0, 8) + '-' + hex.slice(8, 12) + '-' + hex.slice(12, 16) + '-' + hex.slice(16, 20) + '-' + hex.slice(20, 32);
    };

    const identify = async (idOrData, maybeData) => {
        let rawId;
        let data;
        if (typeof idOrData === 'string') {
            rawId = idOrData;
            data = (maybeData && typeof maybeData === 'object') ? maybeData : undefined;
        } else if (idOrData && typeof idOrData === 'object') {
            data = idOrData;
        }
        await identityReady;
        if (rawId) {
            const id = await uuidV5(rawId);
            if (id !== identity) {
                // The cache token names the previous session; with it the
                // server would skip creating the new one and write events
                // under a session id that has no row (upstream resets too).
                identity = id;
                cache = undefined;
            }
        }
        const payload = { ...getPayload() };
        const merged = mergeData(data);
        if (merged) payload.data = merged;
        return send(payload, 'identify');
    };

    /* Start */

    if (!window.umami) {
        window.umami = {
            track,
            identify,
        };
    }

    let currentUrl = parseURL(href);
    let currentRef = referrer !== hostname ? dropMagnetHref(referrer) : '';
    let title = document.title;
    let cache;
    let initialized;
    // config.id (the gin session id) hashed once; track() waits for it so the
    // first pageview carries the id too. No config.id → no id, ip+UA session.
    let identity;
    const identityReady = uuidV5(config.id).then(id => { identity = id; }, () => {});

    if (autoTrack && !trackingDisabled()) {
        if (document.readyState === 'complete') {
            init();
        } else {
            document.addEventListener('readystatechange', init, true);
        }
    }
    return window.umami;
}