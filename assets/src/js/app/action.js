import av from '../lib/av';
import { clearBusy } from '../lib/actionBusy';
import { reveal as bringIntoView, stillAtPress } from '../lib/stickyStatus';

// The button that started the job comes back with the player's template
// (lib/progressLog.js), while the player still buffers out of sight: a press
// there replays the job, and for a player that never gets to canplay that is
// the way out (prod 2026-10-15: held until canplay, the button was dead and
// the player hidden). A player still hidden after NOT_READY_MS is counted
// (Umami player-not-ready), with what its element was doing.
const NOT_READY_MS = 30 * 1000;
// The slow-start box (partials/file.html, [data-slow-start]), right after the
// card's log: shown when the player says it has not started (player-dead,
// lib/player/dead-player.js startVerdict) -- "taking long" and three ways on
// (download, try again, report) at 30 s, the spinner going on: a slow swarm
// is legitimate (owner, 2026-12). "Failed" only once the transcoder's restart
// after nginx-vod's refusal has failed too: the running step is marked
// failed, the log says why. Gone when the player shows, revives, or a new
// job takes the log. Before 2026-12 the 30 s were telemetry only: an endless
// spinner over a full bar, every step "done". Looked up when it is needed,
// never kept: an in-place toggle (the watched mark, a rating) renders the
// card around the running log anew (lib/loadAsyncView.js keepJobs), and the
// box with it.
function slowBox(self) {
    const box = self.nextElementSibling;
    return box && box.hasAttribute('data-slow-start') ? box : null;
}
av(async function() {
    const self = this;
    if (self._actionTeardown) self._actionTeardown();
    const progress = self.querySelector('[data-async-progress-log]');
    // No job log: the request was refused (action/post's card). Into view,
    // like everything else a press produces (lib/stickyStatus.js reveal).
    if (!progress) { bringIntoView(self.firstElementChild); return; }
    const el = document.createElement('div');
    let gone = false;
    let rendered = false;
    let backstop = null;
    // The press this job answers: the forms busy for this log when its
    // response came in (the pressed one, and the page's start form a card's
    // retry marks). Released by this job only while still busy from that
    // press -- a newer press into the same log (ZIP after TAR) is
    // someone else's -- wherever they are by then: a swap that keeps this log
    // renders its start form anew, busy from the same press
    // (lib/loadAsyncView.js, carryBusy).
    const busyHere = () => Array.from(document.querySelectorAll('form[data-busy="true"]'))
        .filter((f) => f.getAttribute('data-async-target') === `#${self.id}`);
    const presses = new Set(busyHere().map((f) => f.dataset.busyPress));
    let sdk;
    // The running step's tag (services/job: its words), for the one this
    // job's slow start marks failed.
    let stageTag = null;
    const hideSlow = () => {
        const slow = slowBox(self);
        if (slow) slow.classList.add('hidden');
    };
    const changed = () => document.dispatchEvent(new CustomEvent('transfer-activity'));
    const endPreparation = () => {
        delete progress.dataset.transferPreparing;
        changed();
    };
    const unlisten = () => {
        window.removeEventListener('player_ready', reveal);
        window.removeEventListener('player_show', reveal);
    };
    const onDead = (e) => {
        const slow = slowBox(self);
        if (gone || !slow) return;
        const failed = !!(e.detail && e.detail.verdict === 'failed');
        // Failed with the log in sight: the log says it, on the step that
        // failed. The player already shown (it got to canplay and no
        // further): the box says it.
        const logSays = failed && !!sdk && !!stageTag && progress.isConnected && !progress.classList.contains('hidden');
        for (const t of slow.querySelectorAll('[data-slow-title]')) {
            t.hidden = logSays || t.getAttribute('data-slow-title') !== (failed ? 'failed' : 'slow');
        }
        slow.classList.remove('hidden');
        if (logSays) sdk.error(stageTag, slow.getAttribute('data-failed-text') || '');
        bringIntoView(slow);
    };
    const release = () => {
        clearTimeout(backstop);
        backstop = null;
        // Only while this job's log is still on the page: a new press into
        // the same #log replaces it (Turnstile's step) before this view is
        // torn down.
        if (!progress.isConnected) return;
        for (const f of busyHere()) if (presses.has(f.dataset.busyPress)) clearBusy(f);
    };
    const reveal = () => {
        unlisten();
        progress.classList.add('hidden');
        el.classList.remove('hidden');
        hideSlow();
        endPreparation();
        release();
        // The file's card from its top, not the least scroll (stickyStatus.js
        // reveal, `card`).
        bringIntoView(el, document, { card: true });
    };
    const notReady = () => {
        backstop = null;
        const m = el.querySelector('video, audio');
        if (gone || !progress.isConnected || !m || !window.umami) return;
        // Which way it went: nothing loading (preload none, no gesture to
        // play), metadata only, stuck on the network, a decode error; the
        // resume prompt up behind the fold; MSE (hls.js), native HLS or a file.
        const src = m.currentSrc || '';
        window.umami.track('player-not-ready', {
            kind: m.tagName.toLowerCase(), rs: m.readyState, ns: m.networkState,
            err: m.error ? m.error.code : 0, paused: m.paused, preload: m.preload,
            resume: !!el.querySelector('.wt-resume-prompt'),
            src: src.startsWith('blob:') ? 'mse' : src.includes('.m3u8') ? 'hls' : src ? 'file' : 'none',
        });
    };
    const onClose = (ev) => {
        if (ev.target.closest('.closeable-close')) endPreparation();
    };
    self._actionTeardown = () => {
        gone = true;
        unlisten();
        hideSlow();
        el.removeEventListener('player-dead', onDead);
        el.removeEventListener('player-revived', hideSlow);
        clearTimeout(backstop);
        progress.removeEventListener('click', onClose);
        if (sdk) sdk.destroy();
        endPreparation();
    };
    progress.dataset.transferPreparing = '';
    progress.addEventListener('click', onClose);
    changed();
    const initProgressLog = (await import('../lib/progressLog')).initProgressLog;
    if (gone) return;
    sdk = initProgressLog(progress, function(ev) {
        if (gone) return;
        if (ev.level === 'inprogress') stageTag = ev.tag;
        if (ev.level === 'error' || ev.level === 'download' || ev.level === 'redirect' || (ev.level === 'close' && !rendered)) {
            endPreparation();
        }
        // The log renders under the buttons, below the fold on most screens
        // (2026-10-14): each new step, card or verdict is brought into view --
        // never the per-second status ticks.
        if (ev.level === 'inprogress' || ev.level === 'custom' || ev.level === 'error' || ev.level === 'warn' || (ev.level === 'done' && ev.message)) {
            bringIntoView(progress);
        }
        // The download card: its "start download" is what the viewer came
        // for, and the link needs a second click -- focused, so Enter starts
        // it and a screen reader says where they are. Only while the viewer
        // is still at the press: not after they scrolled away, and not out of
        // a field they are typing in (their Enter would start the download).
        if (ev.level === 'custom') {
            const start = progress.querySelector('[data-transfer-download]');
            const ae = document.activeElement;
            const dialog = self.closest('dialog');
            const here = !ae || ae === document.body || self.contains(ae)
                || (ae.form && ae.form.getAttribute('data-async-target') === `#${self.id}`)
                || (dialog && dialog.contains(ae)); // TAR/ZIP: the dialog's ✕ had it
            if (start && here && stillAtPress(window)) start.focus({ preventScroll: true });
        }
        if (ev.level !== 'rendertemplate') return;
        rendered = true;
        // A finished job is not yet a ready player. Keep preparation until
        // canplay, or a player card that needs to be shown (player_show).
        window.addEventListener('player_ready', reveal);
        window.addEventListener('player_show', reveal);
        clearTimeout(backstop);
        backstop = setTimeout(notReady, NOT_READY_MS);
        el.classList.add('hidden', 'mb-5');
        // The player's verdict on its start, from its element (Player.jsx).
        el.addEventListener('player-dead', onDead);
        el.addEventListener('player-revived', hideSlow);
        self.appendChild(el);
        ev.render(el);
        // Download cards and image previews have no player readiness event.
        // An image has no height until it loads: brought into view then.
        if (!el.querySelector('video, audio')) {
            reveal();
            const img = el.querySelector('img');
            if (img && !img.complete) img.addEventListener('load', () => bringIntoView(el, document, { card: true }), { once: true });
        }
    });
}, function() {
    if (this._actionTeardown) {
        this._actionTeardown();
        this._actionTeardown = null;
    }
});

export {};
