// Full speed for the rest of the file: the try the grace popup offers
// (docs/rewards.md, "The film reward"; docs/player.md, "Full speed from the
// popup"). Shared with the file's page (app/resource/get.js), so it imports none
// of the player's code.

// stream-restart.js NOTE_KEY.
const NOTE_KEY = 'wt-stream-restart';
const TIMEOUT_MS = 10 * 1000;

// startFilm asks the server for the try. true: it has answered (it runs, sign in
// first, not to be had), and the next start of the stream shows which; false: it
// failed or was silent for 10 s.
export async function startFilm({ resourceID, itemID, win = window }) {
    const post = () => win.fetch('/stream-video/film', {
        method: 'POST',
        body: new URLSearchParams({ 'resource-id': resourceID, 'item-id': itemID }),
        headers: { 'X-CSRF-TOKEN': win._CSRF },
    });
    const ask = async () => {
        let res = await post();
        // The page's token is of a session that is gone: the 400 has the current
        // one (hooks/useWatchHistory.js takeFreshCSRF).
        const token = res.status === 400 && res.headers.get('X-CSRF-Token');
        if (token) {
            win._CSRF = token;
            res = await post();
        }
        return [204, 401, 409].includes(res.status);
    };
    let timer;
    const silent = new Promise((resolve) => { timer = setTimeout(resolve, TIMEOUT_MS, false); });
    try {
        return await Promise.race([ask(), silent]);
    } catch {
        return false;
    } finally {
        clearTimeout(timer);
    }
}

// Back from the sign-in the popup sent a guest to: the note names this form's
// file (`film`), so the try is asked for before the stream starts, and the first
// start already has the speed. Once: `film` goes, the place in the note stays
// for the player. Never throws -- the caller starts the stream whatever came of it.
export async function startFilmAtReturn(form, win = window) {
    try {
        const { film, ...note } = JSON.parse(win.localStorage.getItem(NOTE_KEY)) || {};
        const field = (name) => form.querySelector(`input[name="${name}"]`)?.value;
        if (!film || film !== field('item-id') || note.resourceID !== field('resource-id') || !(Date.now() <= note.until)) return;
        win.localStorage.setItem(NOTE_KEY, JSON.stringify(note));
        await startFilm({ resourceID: note.resourceID, itemID: film, win });
    } catch { /* no storage, a broken note: an ordinary start */ }
}

// filmPopup wires the popup's button of the try (partials/action/grace_popup.html):
// a guest's link to the sign-in, or the button that starts it in place, busy from
// the press (a second one is swallowed: .btn-busy stops the pointer, not Enter)
// until failed(). null: this popup has no try to offer.
export function filmPopup(el, { onSignIn, onStart }) {
    const link = el.querySelector('.film-sign-in');
    if (link) link.addEventListener('click', onSignIn);
    const btn = el.querySelector('.film-start');
    if (!btn) return link && { failed() {} };
    const spinner = document.createElement('span');
    spinner.className = 'loading loading-spinner loading-xs';
    spinner.setAttribute('aria-hidden', 'true');
    const show = ({ busy }) => {
        btn.classList.toggle('btn-busy', busy);
        for (const a of ['aria-busy', 'aria-disabled']) btn.setAttribute(a, busy);
        if (busy) btn.prepend(spinner);
        else spinner.remove();
        const line = el.querySelector('.film-failed');
        line.textContent = busy ? '' : line.dataset.failed;
    };
    btn.addEventListener('click', () => {
        if (btn.classList.contains('btn-busy')) return;
        show({ busy: true });
        onStart();
    });
    return { failed: () => show({ busy: false }) };
}
