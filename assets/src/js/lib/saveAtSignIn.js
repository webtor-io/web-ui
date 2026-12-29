// "Add to library" of a visitor without an account is a link to the sign-in
// ([data-save-at-sign-in]: the library button, the cards after a download and
// at a video's end), and so is the no-seeders card's way to the trial copy
// (with data-save-to="vault"). What it was pressed for is kept here and done
// once the person is back on that page, signed in. In localStorage: a sign-in
// link from the mail opens in another tab.
const KEY = 'save-at-sign-in';
const TTL_MS = 60 * 60 * 1000;

function onClick(e) {
    const link = e.target.closest?.('[data-save-at-sign-in]');
    if (!link) return;
    try {
        window.localStorage.setItem(KEY, JSON.stringify({ id: link.dataset.saveAtSignIn, to: link.dataset.saveTo, at: Date.now() }));
    } catch { /* no storage: pressed again after the sign-in */ }
}

// Capture, once per document: async.js stops the click of a link it takes.
export function noteSaveAtSignIn(doc) {
    doc.addEventListener('click', onClick, true); // the same listener twice is one
}

// Presses the page's own "Add to library" for the person, if this is the page
// they left to sign in from. findForm waits for the library button to be there;
// the first of its forms tells whose page it is. Where the torrent is in the
// library already there is nothing to press, and the note goes too: left, it
// would undo a removal. For the Vault it is the Save to Vault window, open on
// the way back: only the trial's own form for this torrent is sent. Any other
// window, the points form above all, is the person's to answer.
export async function saveAtSignIn(findForm) {
    let note = null;
    try { note = JSON.parse(window.localStorage.getItem(KEY)); } catch { /* none */ }
    if (!note || !(Date.now() - note.at < TTL_MS)) return;
    const form = await findForm(() => document.querySelector(note.to === 'vault' ? '#pledge-modal form' : '#library-button form'));
    if (note.to === 'vault') {
        if (!form) return;
        window.localStorage.removeItem(KEY);
        // Not click(): it would count as a press in the window.
        if (form.elements.reward && form.elements.resource_id.value === note.id) form.requestSubmit();
        return;
    }
    if (form?.elements.resource_id.value !== note.id) return;
    window.localStorage.removeItem(KEY);
    if (!form.matches('[action$="/lib/add"]')) return;
    window.umami?.track('add-to-library-at-sign-in');
    form.querySelector('button[type="submit"]').click();
}
