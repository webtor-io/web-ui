import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';
import { initNextStep } from './nextStep.js';
import { libraryAddOffered, librarySaved } from './libraryAdd.js';
import { notePress } from './stickyStatus.js';

// The card as templates/partials/next_step/download.html renders it: a guest's
// save is a link to the sign-in, the control group's marker is empty.
const block = (step, arm, body = '', attrs = '') => `<div data-step="${step}" data-umami-impression="next-step-shown" data-umami-impression-step="${step}"
    data-umami-impression-surface="download" data-umami-impression-arm="${arm}" data-impression-scope="visit"${attrs}>${body}</div>`;
const dismiss = '<button type="button" data-hint-dismiss>No</button>';
const addForm = '<form method="post" action="/en/lib/add" data-async-target="#library-button" data-failed="It failed"><button type="submit">Add to library</button></form>';
const signIn = '<a href="/login" data-save-at-sign-in="1">Add to library</a>';
function markup(main, guest, arm) {
    if (arm === 'control') return `<div id="next-step-download" hidden>${block(main, arm)}</div>`;
    const save = guest ? signIn : addForm;
    return `<p class="sr-only" role="status" data-next-step-announce></p>
        <div id="next-step-download" data-hint="next-step" data-dismiss-key="next-step-download-${main}-dismissed" hidden>
            ${block(main, arm, `<h2>The ${main} step</h2>${main === 'save' ? save : ''}${dismiss}`)}
        </div>`;
}
const libraryForm = (path) => (path ? `<form method="post" action="${path}" data-async-target="#library-button"></form>` : '');

// The resource page with the script started on its card. lib: the action of the
// library button's form, none for the control group's link or an emptied button.
function page(t, { main = 'save', guest = false, arm = 'treatment', lib = '/en/lib/add', dismissed = [], blocked = false } = {}) {
    const win = new JSDOM(`<!doctype html><main id="main">
        <div id="library-button">${guest ? signIn : libraryForm(lib)}</div>
        ${markup(main, guest, arm)}
        <div id="file"><button id="opener">Download</button><dialog><div id="log"></div></dialog></div>
    </main>`, { url: 'https://webtor.example/en/page' }).window;
    const doc = win.document;
    for (const key of dismissed) win.localStorage.setItem(key, '1');
    const storage = Object.fromEntries(['localStorage', 'sessionStorage'].map((area) => [area, win[area]]));
    if (blocked) {
        for (const area of Object.keys(storage)) {
            Object.defineProperty(win, area, { get() { throw new Error('SecurityError'); }, configurable: true });
        }
    }
    // The visit scope of lib/impression.js reads globalThis.sessionStorage.
    Object.defineProperty(globalThis, 'sessionStorage', { get: () => win.sessionStorage, configurable: true });
    t.after(() => { delete globalThis.sessionStorage; });

    win._nxArm = arm;
    win._oneHint = arm !== 'control';
    const calls = [];
    win.umami = { track: (name, props) => calls.push([name, props]) };
    const errors = [];
    win.toast = { error: (msg) => errors.push(msg) };
    const thrown = []; // a listener's error ends here, not in the test
    win.addEventListener('error', (e) => { e.preventDefault(); thrown.push(e.message); });
    const scrolls = [];
    win.scrollTo = (opts) => scrolls.push(opts);
    // Timers run by hand: tick().
    const timers = new Map();
    win.setTimeout = (fn) => { timers.set(timers.size + 1, fn); return timers.size; };
    win.clearTimeout = (id) => { if (timers.has(id)) timers.set(id, () => {}); };
    const tick = () => { for (const fn of timers.values()) fn(); timers.clear(); };
    // What is left of a click at the end of its way: it got there, and nobody
    // cancelled it. Cancelled here, or jsdom would try to navigate.
    const clicks = [];
    win.addEventListener('click', (e) => { clicks.push(e.defaultPrevented); e.preventDefault(); });

    const card = doc.getElementById('next-step-download');
    const stop = initNextStep(card);
    const step = (name) => card.querySelector(`[data-step="${name}"]`);
    const async = (id = 'library-button') => win.dispatchEvent(new win.CustomEvent('async', { detail: { target: doc.getElementById(id) } }));
    return {
        win, doc, card, calls, errors, thrown, scrolls, clicks, storage, stop, step, tick, async,
        // The steps in sight.
        visible: () => (card.hidden ? [] : [...card.querySelectorAll('[data-step]')].filter((s) => !s.hidden).map((s) => s.dataset.step)),
        // The job fills the dialog, and the person presses the link in it.
        download() {
            doc.getElementById('log').innerHTML = '<a data-transfer-download download href="/dl"><svg></svg><span>Start download</span></a>';
            doc.querySelector('a[data-transfer-download] span').dispatchEvent(new win.MouseEvent('click', { bubbles: true, cancelable: true }));
        },
        // lib/async.js puts the answer into the button, then fires the event.
        library(path) {
            doc.getElementById('library-button').innerHTML = libraryForm(path);
            async();
        },
        press: (name) => step(name).querySelector('[data-hint-dismiss]').click(),
        said: () => doc.querySelector('[data-next-step-announce]').textContent,
    };
}
const shown = (step, arm = 'treatment') => ['next-step-shown', { step, surface: 'download', arm }];
const DONE = ['next-step-done', { step: 'save', surface: 'download', arm: 'treatment' }];

test('a download shows the save step, counted once', (t) => {
    const p = page(t);
    assert.deepEqual(p.visible(), [], 'hidden until the download');
    p.doc.getElementById('opener').click();
    assert.deepEqual(p.visible(), [], 'another click');
    p.download();
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual(p.calls, [shown('save')]);
    p.download();
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual(p.calls, [shown('save')], 'a second download: the card is up already');
    assert.deepEqual(p.clicks, [false, false, false], 'every click went its own way');
});

test('the keyboard: Enter on the link is a click on the link itself', (t) => {
    const p = page(t);
    p.doc.getElementById('log').innerHTML = '<a data-transfer-download download href="/dl">Start download</a>';
    p.doc.querySelector('a[data-transfer-download]').click();
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual(p.clicks, [false]);
});

test('no save card for a torrent already in the library', (t) => {
    // Saved with the page's own button after the page was drawn.
    const p = page(t);
    p.library('/en/lib/remove');
    p.download();
    assert.deepEqual(p.visible(), []);
    assert.deepEqual(p.calls, []);
    // Nor where the button has no form to save with.
    const none = page(t, { lib: '' });
    none.download();
    assert.deepEqual(none.visible(), []);
});

test('a Stremio card does not wait for the library button', (t) => {
    const p = page(t, { main: 'stremio', lib: '' });
    p.download();
    assert.deepEqual(p.visible(), ['stremio']);
    // Nor does it end with a save: in the library since before the download.
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), ['stremio']);
    assert.deepEqual(p.calls, [shown('stremio')]);
});

// lib/saveAtSignIn.js does the saving, once the person is back.
test('without an account the save step leads to the sign-in', (t) => {
    const p = page(t, { guest: true });
    p.download();
    assert.deepEqual(p.visible(), ['save']);
    assert.equal(p.step('save').querySelector('form'), null, 'fixture');
    p.async(); // the button drawn again, still a link
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual([p.calls, p.errors, p.thrown], [[shown('save')], [], []], 'no save, and none that failed');
    p.press('save');
    assert.deepEqual(p.visible(), []);
});

test('a dismissed card does not come back', (t) => {
    const p = page(t, { dismissed: ['next-step-download-save-dismissed'] });
    p.download();
    assert.deepEqual(p.visible(), []);
    assert.deepEqual(p.calls, []);
    // The key is the step's: closing one step says nothing of another.
    const other = page(t, { main: 'stremio', dismissed: ['next-step-download-save-dismissed'] });
    other.download();
    assert.deepEqual(other.visible(), ['stremio']);
});

test('saving closes the card, and counts the save', (t) => {
    const p = page(t);
    p.download();
    p.async('file');
    assert.deepEqual(p.visible(), ['save'], 'another part of the page was redrawn');
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), []);
    // Nav and title come with the same answer, each with an event of its own.
    p.async();
    assert.deepEqual(p.calls, [shown('save'), DONE]);
});

test('a save that failed leaves the card on the save step', (t) => {
    const p = page(t);
    p.download();
    // A bare 400, 403 or 500 empties the button.
    p.library('');
    assert.deepEqual(p.visible(), ['save']);
    // An error the server redirects with draws the button anew, still unsaved.
    p.library('/en/lib/add');
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual(p.calls, [shown('save')], 'no save counted');
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), [], 'the next try went through');
    assert.deepEqual(p.calls.at(-1), DONE);
});

test('a save that failed is said, by the page\'s toast', (t) => {
    const p = page(t);
    p.library('');
    assert.deepEqual(p.errors, [], 'no card yet: the page\'s own button');
    p.library('/en/lib/add');
    p.download();
    p.async('file');
    assert.deepEqual(p.errors, [], 'another part of the page was redrawn');
    p.library('');
    p.library('/en/lib/add');
    assert.deepEqual(p.errors, ['It failed', 'It failed'], 'each try');
    p.library('/en/lib/remove');
    p.async('file');
    p.library('/en/lib/add');
    assert.equal(p.errors.length, 2, 'saved, then taken out of the library: neither failed');
    const closed = page(t);
    closed.download();
    closed.press('save');
    closed.library('');
    const other = page(t, { main: 'stremio' });
    other.download();
    other.library('');
    const control = page(t, { arm: 'control' });
    control.download();
    control.library('');
    assert.deepEqual([closed, other, control].map((p) => p.errors), [[], [], []]);
});

test('Not now closes for good', (t) => {
    for (const [main, key] of [['save', 'next-step-download-save-dismissed'], ['stremio', 'next-step-download-stremio-dismissed']]) {
        const p = page(t, { main });
        p.download();
        p.press(main);
        assert.deepEqual(p.visible(), []);
        assert.ok(Number(p.storage.localStorage.getItem(key)) > 0);
        p.download();
        assert.deepEqual(p.visible(), []);
    }
});

test('shown again in one page load: counted once, a second save is a save', (t) => {
    const p = page(t);
    p.download();
    p.library('/en/lib/remove');
    // Taken out of the library with the page's button, downloaded again.
    p.library('/en/lib/add');
    p.download();
    assert.deepEqual(p.visible(), ['save']);
    assert.deepEqual(p.calls, [shown('save'), DONE]);
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), []);
    assert.deepEqual(p.calls, [shown('save'), DONE, DONE]);
});

test('blocked storage and no analytics: the card works, and closes', (t) => {
    const p = page(t, { blocked: true });
    delete p.win.umami;
    p.download();
    assert.deepEqual(p.visible(), ['save']);
    p.press('save');
    assert.deepEqual(p.visible(), []);
    p.download();
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), []);
    assert.deepEqual(p.thrown, []);
});

test('a card that lands above the screen is brought into view', (t) => {
    for (const [top, scrolls] of [[-260, 1], [200, 0]]) {
        const p = page(t);
        p.win.innerHeight = 700;
        p.card.getBoundingClientRect = () => ({ top, bottom: top + 200, height: 200 });
        // The press that started the job (lib/actionBusy.js), then a wheel over
        // the job's log: the page under the dialog has not moved.
        notePress(p.win);
        p.win.dispatchEvent(new p.win.Event('wheel'));
        p.download();
        assert.equal(p.scrolls.length, scrolls, `top ${top}`);
        if (scrolls) assert.ok(p.scrolls[0].top < 0, 'up, to the card');
        p.download();
        assert.equal(p.scrolls.length, scrolls, 'a second download, the card is up: the page stays');
    }
});

test('a screen reader hears the step, once the dialog has had time to close', (t) => {
    const p = page(t);
    p.doc.getElementById('opener').focus();
    p.download();
    assert.equal(p.said(), '', 'not under the open dialog');
    p.tick();
    assert.equal(p.said(), 'The save step');
    p.library('/en/lib/remove');
    assert.equal(p.said(), '', 'nothing left behind by a closed card');
    assert.equal(p.doc.activeElement.id, 'opener', 'the focus stays');

    // Closed before it was said.
    const quick = page(t);
    quick.download();
    quick.press('save');
    quick.tick();
    assert.equal(quick.said(), '');
});

test('control: a download counts the marker, nothing else', (t) => {
    // A guest of the control group has a sign-in link for a library button.
    const p = page(t, { arm: 'control', lib: '' });
    p.card.getBoundingClientRect = () => ({ top: -260, bottom: -60, height: 200 });
    p.download();
    assert.deepEqual(p.calls, [shown('save', 'control')]);
    p.download();
    // A member of it saves with the page's button.
    p.library('/en/lib/remove');
    p.tick();
    assert.deepEqual(p.calls, [shown('save', 'control')]);
    assert.deepEqual(p.scrolls, []);
    assert.deepEqual(p.clicks, [false, false]);
    assert.equal(p.storage.sessionStorage.getItem('hint-visit'), null);
});

test('a card that left the document is left alone', (t) => {
    const p = page(t);
    p.card.remove();
    p.download();
    assert.equal(p.card.hidden, true);
    assert.deepEqual(p.calls, []);

    const up = page(t);
    up.download();
    up.card.remove();
    up.library('/en/lib/remove');
    assert.deepEqual(up.calls, [shown('save')], 'the save is the new card\'s to count');
    assert.deepEqual(up.visible(), ['save']);

    const control = page(t, { arm: 'control' });
    control.card.remove();
    control.download();
    assert.deepEqual(control.calls, []);
});

test('teardown stops listening', (t) => {
    const p = page(t);
    p.stop();
    p.download();
    assert.deepEqual(p.visible(), []);

    const up = page(t);
    up.download();
    up.stop();
    up.tick();
    assert.equal(up.said(), '');
    up.library('/en/lib/remove');
    up.press('save');
    assert.deepEqual(up.visible(), ['save']);
    assert.deepEqual(up.calls, [shown('save')]);
    assert.equal(up.storage.localStorage.length, 0);
});

// The watch step in front of the main one, with the question that putting it off
// leads to, and the file card of a video with its Watch button. tv: false where
// Stremio is set up. pick: another file is picked, which redraws #file.
const answers = ['tv', 'device', 'here', 'own'].map((a) => `<button type="button" data-next-step-answer="${a}">${a}</button>`).join('');
const key = (step) => ` data-dismiss-key="next-step-download-${step}-dismissed"`;
const question = (arm, tv) => block('where', arm, `<h2>Where?</h2>${answers}${dismiss}`, `${key('where')} hidden`)
    + (tv ? block('tv', arm, `<h2>On a TV</h2><a href="/en/stremio/configure">How</a>${dismiss}`, `${key('tv')} hidden`) : '')
    + `<div data-step="bye"${key('bye')} hidden><h2>Enjoy</h2></div>`;
function videoPage(t, { action = '/en/stream-video', log = '', busy = false, tv = true, path = '/Show/e1.mkv', dir = '/Show', ticked = [], ...opts } = {}) {
    const p = page(t, opts);
    p.stop();
    const arm = opts.arm ?? 'treatment';
    p.card.insertAdjacentHTML('afterbegin', arm === 'control' ? block('watch', arm)
        : block('watch', arm, `<h2>Watch meanwhile</h2><button type="button" data-next-step-watch>Watch</button>${dismiss}`, key('watch')) + question(arm, tv));
    if (arm !== 'control') p.card.insertAdjacentHTML('beforeend', '<div data-next-step-quiet><a href="/en/profile">Quiet</a></div>');
    if (opts.noMain) p.step(opts.main ?? 'save').remove();
    const pressed = [];
    const pick = (id) => {
        p.doc.getElementById('file').innerHTML = `
            <div data-file-path="${path}">
                <form class="stream" id="form-stream-${id}" action="${action}"${busy ? ' data-busy="1"' : ''}><button type="submit"><span>Watch</span></button></form>
                <div id="log-${id}">${log}</div>
                <dialog id="download-modal-${id}"><a data-transfer-download download href="/dl">Start download</a></dialog>
            </div>
            <div class="js-list-card" data-dir="${dir}">${['tar', 'zip'].map(() => `<form class="js-archive-form">${ticked.map((f) => `<input type="hidden" name="paths" value="${f}">`).join('')}</form>`).join('')}</div>
            <dialog id="progress-modal-dir"><a data-transfer-download download href="/tar">Archive</a></dialog>
            <p id="row"><a data-transfer-download download href="/other">Another file</a></p>`;
        p.doc.querySelector('form.stream button').addEventListener('click', (e) => { e.preventDefault(); pressed.push(id); });
        p.async('file');
    };
    pick('one');
    p.stop = initNextStep(p.card);
    const link = (sel) => p.doc.querySelector(`${sel} a`).click();
    const answer = (a) => p.doc.querySelector(`[data-next-step-answer="${a}"]`).click();
    // The video is put off: the question is up.
    const later = () => { link('[id^="download-modal-"]'); p.press('watch'); };
    return { ...p, pressed, pick, answer, later, file: () => link('[id^="download-modal-"]'), archive: () => link('#progress-modal-dir'), row: () => link('#row') };
}

test('a video that downloads is offered to watch, by the page\'s own button', (t) => {
    const p = videoPage(t);
    p.file();
    assert.deepEqual(p.visible(), ['watch']);
    assert.deepEqual(p.calls, [shown('watch')]);
    p.tick();
    assert.equal(p.said(), 'Watch meanwhile');
    // A save with the page's button is not this step's.
    p.library('/en/lib/remove');
    p.library('/en/lib/add');
    assert.deepEqual([p.visible(), p.errors], [['watch'], []]);
    p.step('watch').querySelector('[data-next-step-watch]').click();
    assert.deepEqual(p.pressed, ['one']);
    assert.deepEqual(p.visible(), [], 'the player takes over');
    assert.equal(p.win.localStorage.length, 0, 'not a refusal');
    assert.deepEqual(p.calls, [shown('watch')]);

    const own = videoPage(t);
    own.file();
    own.doc.querySelector('form.stream span').click();
    assert.deepEqual([own.visible(), own.pressed], [[], ['one']], 'the page\'s button, pressed by the person');
});

test('the main step where there is nothing to watch, or it was tried', (t) => {
    for (const [name, opts] of Object.entries({
        audio: { action: '/en/stream-audio' }, 'a player or a refusal': { log: '<div>x</div>' }, starting: { busy: true },
        refused: { dismissed: ['next-step-download-watch-dismissed'] },
    })) {
        const p = videoPage(t, opts);
        p.file();
        assert.deepEqual(p.visible(), ['save'], name);
        assert.deepEqual(p.calls, [shown('save')], name);
    }
    const row = videoPage(t);
    row.row();
    assert.deepEqual(row.visible(), ['save'], 'a link that is in neither dialog');
    // The main step's refusal is not the watch step's.
    const p = videoPage(t, { dismissed: ['next-step-download-save-dismissed'] });
    p.file();
    assert.deepEqual(p.visible(), ['watch']);
    p.press('watch');
    p.press('where');
    assert.deepEqual(p.visible(), []);
    assert.ok(Number(p.storage.localStorage.getItem('next-step-download-watch-dismissed')) > 0);
    p.file();
    assert.deepEqual(p.visible(), []);
});

test('an archive: the page\'s video is offered where the archive has it', (t) => {
    for (const [name, opts, step] of [
        ['its folder', {}, 'watch'],
        ['the whole torrent', { dir: '/' }, 'watch'],
        ['a folder above', { path: '/Show/S1/e1.mkv' }, 'watch'],
        ['ticked', { ticked: ['/Show/e1.mkv', '/Show/e2.mkv'] }, 'watch'],
        ['its folder ticked', { path: '/Show/S1/e1.mkv', ticked: ['/Show/S1'] }, 'watch'],
        ['another one ticked', { ticked: ['/Show/e2.mkv'] }, 'save'],
        ['the listing is of another folder', { dir: '/Extras' }, 'save'],
        ['a folder whose name begins the same', { path: '/Show 2/e1.mkv' }, 'save'],
        ['audio', { action: '/en/stream-audio' }, 'save'],
        ['watched already', { log: '<div>x</div>' }, 'save'],
        ['starting', { busy: true }, 'save'],
        ['refused', { dismissed: ['next-step-download-watch-dismissed'] }, 'save'],
    ]) {
        const p = videoPage(t, opts);
        p.archive();
        assert.deepEqual(p.visible(), [step], name);
        assert.deepEqual(p.calls, [shown(step)], name);
    }
    const p = videoPage(t);
    p.archive();
    p.step('watch').querySelector('[data-next-step-watch]').click();
    assert.deepEqual([p.pressed, p.visible()], [['one'], []]);
});

test('an archive, on the page as the server renders it', (t) => {
    const p = videoPage(t);
    p.doc.getElementById('file').innerHTML = readFileSync(new URL('./__fixtures__/tool-intent-multi.html', import.meta.url), 'utf8');
    const dialog = p.doc.querySelector('dialog[id^="progress-modal-"]');
    dialog.innerHTML = '<a data-transfer-download download href="/tar">Archive</a>';
    dialog.querySelector('a').click();
    assert.deepEqual(p.visible(), ['watch']);
});

test('later: asks where it will be watched, and the answer picks the next step', (t) => {
    for (const [answer, step] of [['tv', 'tv'], ['device', 'save'], ['here', 'save']]) {
        const p = videoPage(t);
        p.later();
        assert.deepEqual(p.visible(), ['where']);
        assert.equal(p.doc.activeElement.dataset.nextStepAnswer, 'tv', 'the pressed button is gone, the focus is not');
        assert.equal(p.card.querySelector('[data-next-step-quiet]').hidden, true, 'one question at a time');
        p.tick();
        assert.equal(p.said(), 'Where?');
        p.answer(answer);
        assert.deepEqual(p.visible(), [step], answer);
        assert.ok(p.step(step).contains(p.doc.activeElement), answer);
        assert.equal(p.card.querySelector('[data-next-step-quiet]').hidden, step !== 'save', answer);
        assert.deepEqual(p.calls, [shown('watch'), shown('where'), shown(step)], answer);
        p.tick();
        assert.deepEqual(p.visible(), [step], 'only the last word goes by itself');
        p.press(step);
        assert.deepEqual([p.visible(), p.thrown], [[], []], answer);
    }
    // A save from there is a save.
    const p = videoPage(t);
    p.later();
    p.answer('device');
    p.library('/en/lib/remove');
    assert.deepEqual([p.visible(), p.calls.at(-1)], [[], DONE]);
});

test('an answer that needs nothing from us: a word, and the card goes by itself', (t) => {
    for (const [name, answer, opts] of [
        ['their own player', 'own', {}],
        ['in the library already', 'device', { lib: '/en/lib/remove' }],
        ['the save was closed for good', 'here', { dismissed: ['next-step-download-save-dismissed'] }],
        ['nothing to save, Stremio is offered', 'device', { main: 'stremio' }],
        ['nothing to save, Stremio is set up', 'tv', { noMain: true, tv: false }],
    ]) {
        const p = videoPage(t, opts);
        p.later();
        p.answer(answer);
        assert.deepEqual(p.visible(), ['bye'], name);
        assert.deepEqual(p.calls, [shown('watch'), shown('where')], name);
        p.tick();
        assert.deepEqual([p.visible(), p.thrown], [[], []], name);
    }
    // Its action waits for a plan: the focus goes to what can be pressed.
    const locked = videoPage(t);
    const how = locked.step('tv').querySelector('a');
    how.outerHTML = '<button type="button" disabled>How</button><a class="plan" href="/en/trial">Any title</a>';
    locked.later();
    locked.answer('tv');
    assert.equal(locked.doc.activeElement.className, 'plan');
    // Stremio is set up: what is saved is there, so the save is the answer.
    const p = videoPage(t, { tv: false });
    p.later();
    p.answer('tv');
    assert.deepEqual(p.visible(), ['save']);
});

test('the question comes once in a browser, and Close ends it', (t) => {
    const p = videoPage(t);
    p.later();
    p.press('where');
    assert.deepEqual(p.visible(), []);
    p.pick('two');
    p.file();
    assert.deepEqual(p.visible(), ['save'], 'the main step, as after any refusal to watch');
    const again = videoPage(t, { dismissed: ['next-step-download-watch-dismissed'] });
    again.file();
    assert.deepEqual(again.visible(), ['save']);
    // Another file is picked: the question was about the one that is gone.
    for (const answer of [null, 'tv', 'own']) {
        const other = videoPage(t);
        other.later();
        if (answer) other.answer(answer);
        other.pick('two');
        assert.deepEqual(other.visible(), [], answer);
    }
    // Watch pressed on the page while the question is up: it is answered.
    const own = videoPage(t);
    own.later();
    own.doc.querySelector('form.stream span').click();
    assert.deepEqual([own.visible(), own.pressed], [[], ['one']]);
    // Watch pressed at the last word, and a download after it: the new card is
    // not closed by the old one's clock.
    const word = videoPage(t);
    word.later();
    word.answer('own');
    word.doc.querySelector('form.stream span').click();
    word.archive();
    assert.deepEqual(word.visible(), ['save']);
    word.tick();
    assert.deepEqual(word.visible(), ['save']);
    // The page leaves with the last word up.
    const left = videoPage(t);
    left.later();
    left.answer('own');
    left.stop();
    left.tick();
    assert.deepEqual([left.visible(), left.thrown], [['bye'], []]);
});

test('a card with the watch step alone', (t) => {
    const p = videoPage(t, { noMain: true });
    p.row();
    assert.deepEqual(p.visible(), []);
    p.file();
    assert.deepEqual(p.visible(), ['watch']);
    p.library('/en/lib/remove');
    assert.deepEqual(p.visible(), ['watch']);
    p.press('watch');
    p.press('where');
    p.file();
    assert.deepEqual(p.visible(), []);
    assert.deepEqual(p.thrown, []);
});

test('file after file: the offer to watch comes once, and goes with its file', (t) => {
    const p = videoPage(t);
    p.file();
    p.pick('two');
    assert.deepEqual(p.visible(), [], 'its button would press nothing');
    p.file();
    assert.deepEqual(p.visible(), ['save']);
    p.pick('three');
    assert.deepEqual(p.visible(), ['save'], 'the save is the torrent\'s');
});

test('control: the same steps are counted, nothing is pressed or drawn', (t) => {
    const p = videoPage(t, { arm: 'control' });
    p.file();
    assert.deepEqual(p.calls, [shown('watch', 'control')]);
    p.doc.querySelector('form.stream button').click();
    p.archive();
    assert.deepEqual(p.calls, [shown('watch', 'control'), shown('save', 'control')]);
    assert.deepEqual([p.scrolls, p.win.localStorage.length], [[], 0]);
    assert.equal(p.card.hasAttribute('data-dismiss-key'), false);
});

test('the library button as the server renders it: saved, and nothing to add', () => {
    // The menu of a member, with its "new collection" form beside the removal;
    // handlers/resource/collect_test.go keeps the file equal to the render.
    const saved = readFileSync(new URL('../../../../handlers/resource/testdata/library_button_in_library.html', import.meta.url), 'utf8');
    const doc = (html) => new JSDOM(html).window.document;
    const inside = doc(`<div id="library-button">${saved}</div>`);
    assert.equal(librarySaved(inside), true);
    assert.equal(libraryAddOffered(inside), false);
    // Only the page's button counts: the card has a form of its own.
    const outside = doc(`<div id="library-button"></div>${saved}${libraryForm('/en/lib/add')}`);
    assert.equal(librarySaved(outside), false);
    assert.equal(libraryAddOffered(outside), false);
});
