// Was the magic link asked for in this browser? createCode stores the
// attempt's preAuthSessionId in localStorage (supertokens-web-js
// getLoginAttemptInfo) and the emailed link carries the same id in its query.
// Equal means the person who just asked for a link is the one opening it.
export function linkRequestedHere(attemptInfo, preAuthSessionIdFromURL) {
    return !!preAuthSessionIdFromURL && attemptInfo?.preAuthSessionId === preAuthSessionIdFromURL;
}

// verifyMagicLink consumes the link at once only when this browser requested
// it. Anything else -- a link opened on another device, cleared storage, or a
// link someone else requested and got this browser to open -- waits for a
// click on #magic-link-confirm, as SuperTokens' prebuilt UI does: consuming it
// on load would silently swap this browser's session for the link's account.
// A check that throws (storage blocked) falls to the click as well.
// While it waits, the "Verifying, please wait" header would be untrue, so the
// box's data-title/data-subtitle replace it until the click starts verifying.
// The button comes first and the header swap is optional: a page without the
// header ids (an older template during a rolling deploy) must still let the
// person sign in.
export async function verifyMagicLink(el, requestedHere, verify) {
    if (await requestedHere().catch(() => false)) {
        return verify();
    }
    const box = el.querySelector('#magic-link-confirm');
    const title = el.querySelector('#auth-title');
    const subtitle = el.querySelector('#auth-subtitle');
    const verifying = title && subtitle && [title.textContent, subtitle.textContent];
    box.classList.remove('hidden');
    box.querySelector('button').addEventListener('click', () => {
        box.remove();
        if (verifying) [title.textContent, subtitle.textContent] = verifying;
        verify();
    }, {once: true});
    if (verifying) {
        title.textContent = box.dataset.title;
        subtitle.textContent = box.dataset.subtitle;
    }
}
