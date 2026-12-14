// A link's click that is the browser's to carry out, not a script's: a new
// tab or window (Cmd, Ctrl, Shift, the middle button), a download (Alt, the
// download attribute), another frame or window (a target other than _self),
// or a click a listener before has already cancelled. Whatever takes over a
// link's click -- lib/async.js, Umami's hold in lib/umami.js -- leaves these
// alone: taking one over loads the page in this tab instead.
export function leftToBrowser(e, a) {
    const target = a.getAttribute('target');
    return e.defaultPrevented || e.button !== 0
        || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey
        || (!!target && target.toLowerCase() !== '_self')
        || a.hasAttribute('download');
}
