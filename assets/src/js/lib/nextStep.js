import { isDismissed, offerHint, withdrawHint } from './hint.js';
import { librarySaved, stepOutdated } from './libraryAdd.js';
import { notePress, reveal } from './stickyStatus.js';

// The card after a download (templates/partials/next_step/download.html,
// docs/next_steps.md). Rendered hidden; the click that starts a download shows
// its first step. A guest who saves goes on to the second, the sign-in.
//
// In the next-steps control group the card is an empty marker, and showing it
// only counts it.

// A change under an open modal dialog is not read out, and the download link
// sits in one, which closes on that same click.
const SAY_MS = 500;

// Returns its teardown.
export function initNextStep(card) {
    const doc = card.ownerDocument;
    const win = doc.defaultView;
    const control = win._nxArm === 'control';
    const steps = [...card.querySelectorAll('[data-step]')];
    const [main, signIn] = steps; // signIn: only behind a guest's save

    // There before its words are, so that they are read out; none in control.
    const region = doc.querySelector('[data-next-step-announce]');
    let timer;
    const say = (step) => {
        win.clearTimeout(timer);
        if (!region) return;
        region.textContent = '';
        if (step) timer = win.setTimeout(() => { region.textContent = step.querySelector('h2').textContent; }, SAY_MS);
    };
    // Every step set each time: the card may have been closed on the second one
    // and be shown from the first again.
    const show = (step) => {
        for (const s of steps) s.hidden = s !== step;
        if (!offerHint(card)) return false;
        say(step);
        return true;
    };
    const close = () => {
        say(null);
        withdrawHint(card);
    };

    // On the document: a job draws the link, long after the page. Capture, as
    // the status block listens (app/resource/status.js). The click itself is
    // left alone.
    const onClick = (e) => {
        if (!card.hidden || !e.target.closest?.('a[data-transfer-download]')) return;
        if (!control && stepOutdated(main.dataset.step, doc)) return;
        if (!show(main) || control) return;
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
    const onAsync = (e) => {
        if (control || !card.isConnected || card.hidden || main.hidden) return;
        if (main.dataset.step !== 'save') return;
        if (!librarySaved(doc)) {
            if (e.detail?.target?.id === 'library-button') win.toast?.error(main.querySelector('form').dataset.failed);
            return;
        }
        win.umami?.track('next-step-done', { step: 'save', surface: 'download', arm: win._nxArm });
        const focused = main.contains(doc.activeElement);
        if (!signIn || isDismissed(signIn) || !show(signIn)) {
            close();
            return;
        }
        reveal(card, doc); // the second step is taller: on a phone its buttons would be cut off
        // The pressed button is hidden now, and would leave the focus nowhere.
        if (focused) signIn.querySelector('a').focus({ preventScroll: true });
    };
    const onPress = (e) => {
        notePress(win); // whoever presses here is at the card, however they came
        const button = e.target.closest('[data-hint-dismiss]');
        if (!button) return;
        try {
            win.localStorage.setItem(button.closest('[data-dismiss-key]').dataset.dismissKey, String(Date.now()));
        } catch { /* no storage: closed until the next download */ }
        close();
    };
    doc.addEventListener('click', onClick, true);
    win.addEventListener('async', onAsync);
    card.addEventListener('click', onPress);
    return () => {
        win.clearTimeout(timer);
        doc.removeEventListener('click', onClick, true);
        win.removeEventListener('async', onAsync);
        card.removeEventListener('click', onPress);
    };
}
