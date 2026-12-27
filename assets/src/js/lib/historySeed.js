// The first history entry has to be restorable like every later one.
//
// An async navigation pushes an entry WITH a state (url, target, layout), and
// Back re-fetches from it. The entry the visit started on had none: the page
// came from the server, nobody called pushState for it. So Back from the
// first async navigation changed the URL and nothing else -- the address bar
// said "/" and the screen still showed the page the viewer had left.
//
// Found 2026-09-20 from the other end: 500s on "/" and on tool pages, ~40 a
// day. A resource page stranded under "/" keeps running, and the moment one
// of its components reloads itself (the status badge renewing its token, the
// library button) it asks for window.location with ITS layout -- "/" rendered
// through `resource/status_inner`, a template the index view did not have
// then (it has one now, for a renewal that lands there: views/index.html).
//
// Seeded once per document, only if nothing else has claimed the entry.
export function seedInitialEntry(win = window, doc = document, context = 'links') {
    try {
        if (win.history.state) return false;
        const main = doc.querySelector('main[data-async-layout]');
        if (!main) return false; // embed, error pages: nothing to restore into
        win.history.replaceState({
            context,
            url: win.location.pathname + win.location.search,
            fetchParams: undefined,
            targetSelector: 'main',
            layout: main.getAttribute('data-async-layout'),
        }, '', win.location.href);
        return true;
    } catch (e) {
        return false; // sandboxed iframe: history is not ours to write
    }
}

// dropOwnToken takes a link's own-add token (?own=, handlers/session
// own_add.go) out of the address once the page is here. The server reads it
// and answers a full load with a 302 to the address without it, but the
// async navigation fetches through that redirect and pushes the address it
// asked for (async.js asyncLinks): the token stayed in the address bar, in
// the history and in what a visitor copies (2026-12 audit).
//
// A reload is no worse without it: the first load already recorded the add
// in the session (AddOwnFromToken), which is what lets an anonymous visitor
// back in (ResourceLinks.MayOpen) -- with the token or without it, before or
// after its 10 minutes. The entry's own state loses it too (Back re-fetches
// from state.url). No pageview for it (lib/umami.js counts a push or a
// replace to another page only). Returns whether it took it out.
export function dropOwnToken(win = window) {
    try {
        const u = new URL(win.location.href);
        if (!u.searchParams.has('own')) return false;
        u.searchParams.delete('own');
        let state = win.history.state;
        if (state && typeof state.url === 'string') {
            const s = new URL(state.url, u);
            s.searchParams.delete('own');
            state = { ...state, url: s.pathname + s.search + s.hash };
        }
        // The whole href, as the async push it replaces: Umami's hook on
        // replaceState (lib/umami.js handlePush) reads a relative URL with
        // its hash, which differs from the page it counted, and counted the
        // page a second time.
        win.history.replaceState(state, '', u.href);
        return true;
    } catch (e) {
        return false; // sandboxed iframe: history is not ours to write
    }
}

// moveEntry gives the entry the tab stands on another address: what Back and
// a reload open from then on. For a page that must not run twice, as a
// sign-in's, whose address holds a code that works once. visit says that the
// viewer goes to href now, a page of its own to Umami; without it the entry
// moves past Umami's hook on history.replaceState (lib/umami.js), which
// would count a page nobody saw. Returns whether it moved.
export function moveEntry(href, visit, win = window) {
    try {
        const u = new URL(href, win.location.href);
        const {state} = win.history;
        const {replaceState} = visit ? win.history : win.History.prototype;
        // No state yet: left so, seedInitialEntry describes it. The url whole:
        // the path of /.//host/x is //host/x, which Back would fetch from host.
        replaceState.call(win.history, state && { ...state, url: u.href }, '', u.href);
        return true;
    } catch (e) {
        return false; // sandboxed iframe: history is not ours to write
    }
}
