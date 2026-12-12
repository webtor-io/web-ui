// The end of a demo item's clip (owner, 2026-12): the clips are 10-14 s, and
// they ended on a frozen frame with nothing next. The card under the player
// (partials/file.html [data-demo-end], rendered only on a demo item's page)
// comes up when the film ends -- "try your own link", and a guest's sign-in --
// and goes when it plays again. Listened for on the document, in the capture
// phase: media events do not bubble.
function onMedia(e) {
    const m = e.target;
    if (!m || typeof m.matches !== 'function' || !m.matches('video.player')) return;
    const card = m.closest('#file');
    const box = card && card.querySelector('[data-demo-end]');
    if (box) box.classList.toggle('hidden', e.type !== 'ended');
}

// initDemoEnd: once per document (the same listener is added once).
export function initDemoEnd(doc = document) {
    doc.addEventListener('ended', onMedia, true);
    doc.addEventListener('play', onMedia, true);
}
