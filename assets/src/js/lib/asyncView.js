import {makeDebug} from './debug';
const debug = await makeDebug('webtor:embed:message');
export default function init() {
    if (window.av) {
        for (const data  of window.av) {
            initAsyncView(...data);
        }
    }
    window.av = {
        push(data) {
            initAsyncView(...data);
        }
    }
}
// currentHost is where a view of the script at src is in the document now:
// the parent of a <script> with that address, null for none.
function currentHost(src) {
    for (const s of document.querySelectorAll('script[src]')) {
        if (s.src === src) return s.parentElement;
    }
    return null;
}
function initAsyncView(target, init, destroy, src) {
    if (!src) {
        const scripts = target.getElementsByTagName('script');
        src = scripts[scripts.length-1].src;
    }
    const url = new URL(src);
    const name = url.pathname.replace(/\.js$/, '');
    // The element that loaded the script left the document before it ran:
    // its view was rendered again meanwhile (2026-12-10, the demo's player:
    // av() threw on the missing parent, and as executeScriptElements runs a
    // script once per page, the player never started on it again). That
    // render's async:<name> went out with nobody listening yet, so the view
    // is started where it is now; with none in the document, the next
    // render's event starts it.
    if (!target || !target.isConnected) {
        target = currentHost(src);
        // Counted: how often a view's script outlives its element, and
        // whether a view was there to start (docs/analytics.md).
        try { if (window.umami) window.umami.track('view-script-detached', { name, started: !!target }); } catch (e) { /* not worth a view */ }
    }
    if (target) target.setAttribute('data-async-view', name);
    const onLoad = function(e) {
        debug(`webtor:async view script loaded name=%o`, name);
        const target = e.detail.target;
        target.setAttribute('data-async-view', name);
        if (!target.reload) {
            target.reload = function() {
                return new Promise(function(resolve, _) {
                    target.reloadResolve = resolve;
                })
            }
        }
        init.call(target);
    }
    const onDestroy = async (e) => {
        debug(`webtor:async view script destroyed name=%o`, name);
        const event = new CustomEvent(`async:${name}_destroyed`);
        if (destroy) {
            let target = document;
            if (e && e.detail && e.detail.target) {
                target = e.detail.target;
            }
            await destroy.call(target);
        }
        window.dispatchEvent(event);
    }
    let key = `__async${name}_loaded`;
    if (!window[key]) {
        window.addEventListener(`async:${name}`, onLoad);
        window.addEventListener(`async:${name}_destroy`, onDestroy);
        window[key] = true;
        if (target) {
            onLoad({
                detail: {
                    target,
                },
            });
        }
    }

}
