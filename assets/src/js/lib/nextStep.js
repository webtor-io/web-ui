import { offerHint, withdrawHint } from './hint.js';
import { librarySaved, stepOutdated } from './libraryAdd.js';
import { notePress, reveal } from './stickyStatus.js';

// The card after a download (templates/partials/next_step/download.html,
// docs/next_steps.md). Rendered hidden; the click that starts a download shows
// one step: to watch the video meanwhile, or else the main one. "Later" to the
// first asks where the video will be watched, and the answer picks what is next.
//
// In the next-steps control group the card is an empty marker, and showing it
// only counts it.

// A change under an open modal dialog is not read out, and the download link
// sits in one, which closes on that same click.
const SAY_MS = 500;
// How long the last word stays, after an answer that needs nothing from us.
const BYE_MS = 4000;

// Whether the archive of the page's listing (partials/list.html) has the page's
// file in it: of the entries ticked there (app/resource/select.js), or, with
// none, of the whole folder. The listing may have moved on to another folder
// than the file's.
function archived(path, doc) {
    const list = doc.querySelector('.js-list-card');
    const ticked = [...list?.querySelectorAll('.js-archive-form input[name="paths"]') ?? []].map((i) => i.value);
    const taken = ticked.length ? ticked : [list?.dataset.dir];
    return taken.some((p) => p && (path === p || path.startsWith(p.replace(/\/?$/, '/'))));
}

// The page's Watch button for the video that this download link is of, or that
// is in the archive it is of, if nobody has pressed it yet: whatever a press
// brings, a player or a refusal, is in the file card's log. null for any other
// file, and for a link that is in neither dialog (partials/file.html, list.html).
function watchButton(link) {
    const [, of, id] = link.closest('dialog')?.id.match(/^(download|progress)-modal-(.+)$/) ?? [];
    if (!of) return null;
    const doc = link.ownerDocument;
    const card = doc.querySelector('[data-file-path]');
    const form = of === 'download' ? doc.getElementById(`form-stream-${id}`)
        : card && archived(card.dataset.filePath, doc) && card.querySelector('form[id^="form-stream-"]');
    if (!form || !form.getAttribute('action').endsWith('/stream-video') || form.dataset.busy) return null;
    if (doc.getElementById(form.id.replace('form-stream-', 'log-'))?.childElementCount) return null;
    return form.querySelector('button[type="submit"]');
}

// Returns its teardown.
export function initNextStep(card) {
    const doc = card.ownerDocument;
    const win = doc.defaultView;
    const control = win._nxArm === 'control';
    const steps = [...card.querySelectorAll('[data-step]')];
    const [watch, where, tv, bye] = ['watch', 'where', 'tv', 'bye'].map((name) => steps.find((s) => s.dataset.step === name));
    const main = steps.find((s) => ![watch, where, tv, bye].includes(s));
    const quiet = card.querySelector('[data-next-step-quiet]');
    const mainKey = card.dataset.dismissKey;
    let player = null; // the Watch button behind the watch step, once it was shown

    // There before its words are, so that they are read out; none in control.
    const region = doc.querySelector('[data-next-step-announce]');
    let timer;
    let byeTimer;
    const say = (step) => {
        win.clearTimeout(timer);
        if (!region) return;
        region.textContent = '';
        if (step) timer = win.setTimeout(() => { region.textContent = step.querySelector('h2').textContent; }, SAY_MS);
    };
    // Every step set each time: the card may have been closed on the other one.
    const show = (step) => {
        // The card is refused by the key of the step it is about to show.
        if (!control) card.dataset.dismissKey = step.dataset.dismissKey ?? mainKey;
        for (const s of steps) s.hidden = s !== step;
        if (quiet) quiet.hidden = step !== watch && step !== main;
        if (!offerHint(card)) return false;
        say(step);
        return true;
    };
    // The answer to "where will you watch it" picks the step after it.
    const answered = (answer) => {
        const save = main?.dataset.step === 'save' && !stepOutdated('save', doc) ? main : null;
        const next = { tv: tv ?? save, device: save, here: save }[answer];
        // Nothing to offer, or it was closed for good before.
        if (next && show(next)) return focusOn(next);
        if (show(bye)) byeTimer = win.setTimeout(close, BYE_MS);
    };
    // The button just pressed is out of sight: the focus would be lost with it.
    const focusOn = (step) => step.querySelector('a, button:not([disabled])').focus({ preventScroll: true });
    const close = () => {
        win.clearTimeout(byeTimer);
        say(null);
        withdrawHint(card);
    };

    // On the document: a job draws the link, long after the page. Capture, as
    // the status block listens (app/resource/status.js). The click itself is
    // left alone.
    const onClick = (e) => {
        // Watch was pressed, the card's button or the page's: nothing to offer.
        if (!card.hidden && player?.contains(e.target)) close();
        const link = e.target.closest?.('a[data-transfer-download]');
        if (!card.hidden || !link) return;
        // Once in a page's life: someone who downloads file after file would
        // have the page scrolled up to it each time.
        const button = watch && !player && watchButton(link);
        if (button && show(watch)) {
            player = button;
        } else {
            if (!main || (!control && stepOutdated(main.dataset.step, doc))) return;
            if (!show(main)) return;
        }
        if (control) return;
        // The card is above the file, maybe above the screen. The last press
        // reveal() knows of started the job, and a wheel over the job's log
        // since then would read as "scrolled away": this click is a press too.
        notePress(win);
        reveal(card, doc);
    };
    // A save is seen by its result, whichever button made it: the page's own
    // one counts as well while the card is up. The save step is up only until
    // the torrent is saved, so an answer in the library button that leaves it
    // unsaved is a save that failed. The page does not say so (app/layout.js).
    // Without an account the step has no form, it leads to the sign-in.
    const onAsync = (e) => {
        if (!card.isConnected || card.hidden) return;
        // Another file was picked: the card's button would press nothing, and the
        // question was about the file that is gone.
        if (player && main?.hidden !== false && !player.isConnected) close();
        if (control || !main || main.hidden) return;
        const form = main.querySelector('form');
        if (!form) return;
        if (!librarySaved(doc)) {
            if (e.detail?.target?.id === 'library-button') win.toast?.error(form.dataset.failed);
            return;
        }
        win.umami?.track('next-step-done', { step: 'save', surface: 'download', arm: win._nxArm });
        close();
    };
    const onPress = (e) => {
        notePress(win); // whoever presses here is at the card, however they came
        // The page's own button, pressed for the person: its captcha, busy state
        // and event come with it, and onClick closes the card.
        if (e.target.closest('[data-next-step-watch]')) player.click();
        const answer = e.target.closest('[data-next-step-answer]');
        if (answer) return answered(answer.dataset.nextStepAnswer);
        const button = e.target.closest('[data-hint-dismiss]');
        if (!button) return;
        try {
            win.localStorage.setItem(button.closest('[data-dismiss-key]').dataset.dismissKey, String(Date.now()));
        } catch { /* no storage: closed until the next download */ }
        // "Later" is said once in a browser, so the question comes once too.
        if (where && watch.contains(button) && show(where)) return focusOn(where);
        close();
    };
    doc.addEventListener('click', onClick, true);
    win.addEventListener('async', onAsync);
    card.addEventListener('click', onPress);
    return () => {
        win.clearTimeout(timer);
        win.clearTimeout(byeTimer);
        doc.removeEventListener('click', onClick, true);
        win.removeEventListener('async', onAsync);
        card.removeEventListener('click', onPress);
    };
}
