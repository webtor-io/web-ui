import { test, after } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// app/action.js (here, not next to it: every file in app/ is a webpack
// entry): the job's log, and the player it renders -- kept out of
// sight until it can play (player_ready), or until it has something the
// viewer must see before that (player_show: the stream restart's card,
// lib/player/Player.jsx). Chrome, 2026-09-30 (scenario 9b): a restarted job
// whose new session was dead at its first request never got to canplay; its
// card sat in the hidden render, and the viewer read "waiting for the player"
// for minutes.
const dom = new JSDOM(`<!doctype html><body><form id="watch" action="/stream-video" method="post" data-async-target="#host"><button type="submit">Watch</button></form><div id="host"><script id="s"></script>
    <div class="progress-alert" data-async-progress-log="/log/1"><div class="log-target"></div></div>
    </div></body>`, { url: 'https://webtor.io/r' });
const w = dom.window;
// The job's log is an EventSource; this one is fed by hand.
const sources = [];
class FakeEventSource {
    constructor(url) { this.url = url; this.onmessage = null; sources.push(this); }
    close() {}
}
w.EventSource = FakeEventSource;
for (const k of ['window', 'document', 'navigator', 'HTMLElement', 'Event', 'CustomEvent', 'Node', 'MutationObserver', 'EventSource']) {
    Object.defineProperty(globalThis, k, { value: k === 'window' ? w : w[k], configurable: true, writable: true });
}
Object.defineProperty(w.document, 'currentScript', { value: w.document.getElementById('s'), configurable: true });
after(() => w.close());

await import('../../app/action.js');
const [, init, destroy] = w.av[0];

// start: the view's init, then the job's render of the player.
async function start() {
    const host = w.document.getElementById('host');
    const progress = host.querySelector('.progress-alert');
    progress.classList.remove('hidden');
    await init.call(host);
    const src = sources.at(-1);
    src.onmessage({ data: JSON.stringify({ level: 'rendertemplate', tag: 'rendering action', body: '<div class="rendered-player"><video></video></div>' }) });
    const el = Array.from(host.querySelectorAll('.rendered-player')).at(-1).parentElement;
    return { progress, el };
}

test('the rendered player waits out of sight under the log until it can play', async () => {
    const { progress, el } = await start();
    assert.equal(el.classList.contains('hidden'), true, 'hidden while the player loads');
    assert.equal(progress.classList.contains('hidden'), false, 'the log says what is going on');
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal(el.classList.contains('hidden'), false);
    assert.equal(progress.classList.contains('hidden'), true);
});

test('a player with a card before its first frame is shown: the card, not the log', async () => {
    const { progress, el } = await start();
    assert.equal(el.classList.contains('hidden'), true);
    w.dispatchEvent(new w.CustomEvent('player_show'));
    assert.equal(el.classList.contains('hidden'), false, 'the player -- and its card -- in sight');
    assert.equal(progress.classList.contains('hidden'), true, 'one message: the log goes');
    // canplay after all (the card's own restart, a stall's reload): nothing
    // more to do.
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal(el.classList.contains('hidden'), false);
});


test('preparation survives job close until media is ready, and ends on teardown', async () => {
    const { progress } = await start();
    assert.ok('transferPreparing' in progress.dataset);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'close' }) });
    assert.ok('transferPreparing' in progress.dataset, 'job done, player not ready yet');
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal('transferPreparing' in progress.dataset, false);
    await start();
    destroy.call(w.document.getElementById('host'));
    assert.equal('transferPreparing' in progress.dataset, false);
});

test('failed preparation does not latch viewer presence', async () => {
    const host = w.document.getElementById('host');
    await init.call(host);
    const progress = host.querySelector('.progress-alert');
    assert.ok('transferPreparing' in progress.dataset);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'error', tag: 'load', message: 'failed' }) });
    assert.equal('transferPreparing' in progress.dataset, false);
    destroy.call(host);
});

// The Watch button that started the job (lib/actionBusy.js) comes back with
// the player's template, before the player can play: a player that never
// gets to canplay stays hidden, and a press again is how the viewer gets a
// new one (prod 2026-10-15 07:23-07:49Z, the build that held it).
const { markBusy, isBusy, clearBusy, carryBusy } = await import('../actionBusy.js');
const watch = () => w.document.getElementById('watch');

test('the button comes back with the player\'s template, before the player can play', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    markBusy(watch(), { timeoutMs: 0 });
    const { el } = await start();
    assert.equal(el.classList.contains('hidden'), true, 'still loading out of sight');
    assert.equal(isBusy(watch()), false, 'a press now starts it again');
    t.mock.timers.tick(30 * 1000);
    assert.equal(isBusy(watch()), false);
    destroy.call(w.document.getElementById('host'));
});

test('a player still hidden 30 s after its template is counted, with what its element was doing; a shown one is not', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const events = [];
    w.umami = { track: (name, data) => events.push([name, data]) };
    t.after(() => { delete w.umami; });
    await start();
    t.mock.timers.tick(29 * 1000);
    assert.deepEqual(events, []);
    t.mock.timers.tick(1000);
    assert.deepEqual(events, [['player-not-ready', { kind: 'video', rs: 0, ns: 0, err: 0, paused: true, preload: '', resume: false, src: 'none' }]]);
    events.length = 0;
    await start();
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    t.mock.timers.tick(30 * 1000);
    assert.deepEqual(events, [], 'shown in time');
    destroy.call(w.document.getElementById('host'));
});

test('a job that renders nothing to wait for (a download card) is released by its close', async () => {
    const host = w.document.getElementById('host');
    markBusy(watch(), { timeoutMs: 0 });
    await init.call(host);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'custom', tag: 'card', body: '<div>card</div>' }) });
    assert.equal(isBusy(watch()), true);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'close' }) });
    assert.equal(isBusy(watch()), false);
    destroy.call(host);
    clearBusy(watch());
});

// What the job produces renders under the buttons, below the fold on most
// screens (2026-10-14): app/action.js brings it into view
// (lib/stickyStatus.js reveal) -- each step, card and verdict, the shown
// player, a refusal; never the per-second status ticks.
const { notePress } = await import('../stickyStatus.js');
const scrolls = [];
w.innerHeight = 844;
w.matchMedia = () => ({ matches: false });
w.scrollTo = (o) => scrolls.push(o);
const below = (el) => { el.getBoundingClientRect = () => ({ top: 775, bottom: 869, height: 94 }); };

test('each new step brings the log into view; the status ticks do not', async () => {
    const host = w.document.getElementById('host');
    notePress(w);
    await init.call(host);
    const progress = host.querySelector('.progress-alert');
    below(progress);
    scrolls.length = 0;
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'inprogress', tag: 'warmup', message: 'warming up' }) });
    assert.equal(scrolls.length, 1, 'a step');
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'statusupdate', tag: 'warmup', status: '37%' }) });
    assert.equal(scrolls.length, 1, 'not a tick');
    destroy.call(host);
});

test('the player, once shown, is brought into view', async () => {
    notePress(w);
    const { el } = await start();
    below(el);
    scrolls.length = 0;
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal(scrolls.length, 1);
    destroy.call(w.document.getElementById('host'));
});

// In a file's card (#file, partials/file.html) the player -- and an image
// preview, once loaded -- brings the card from its top, under the navbar: not
// the least scroll, which left the video at a phone's bottom edge
// (lib/stickyStatus.js reveal, `card`). The card's top 560, the player
// 700-887 on a 390x844 phone; the navbar 72 + 12 of air.
async function inFileCard(run) {
    const host = w.document.getElementById('host');
    const file = w.document.createElement('div');
    file.id = 'file';
    host.before(file);
    file.append(host);
    file.getBoundingClientRect = () => ({ top: 560, bottom: 900, height: 340 });
    const at = (el) => { el.getBoundingClientRect = () => ({ top: 700, bottom: 887, height: 187 }); };
    notePress(w);
    try {
        return await run(host, at);
    } finally {
        destroy.call(host);
        file.before(host);
        file.remove();
    }
}

test('the player in a file card: the card from its top', async () => {
    const got = await inFileCard(async (host, at) => {
        const { el } = await start();
        at(el);
        scrolls.length = 0;
        w.dispatchEvent(new w.CustomEvent('player_ready'));
        return scrolls.map((s) => s.top);
    });
    assert.deepEqual(got, [560 - (72 + 12)]);
});

test('an image preview in a file card: the card from its top, once loaded', async () => {
    const got = await inFileCard(async (host, at) => {
        await init.call(host);
        scrolls.length = 0;
        sources.at(-1).onmessage({ data: JSON.stringify({ level: 'rendertemplate', tag: 'img', body: '<div class="wt-preview-mount"><img class="wt-preview-image" src="/p.jpg"></div>' }) });
        const el = host.querySelector('.wt-preview-mount').parentElement;
        at(el);
        host.querySelector('img').dispatchEvent(new w.Event('load'));
        el.remove(); // the next test looks for its own preview
        return scrolls.map((s) => s.top);
    });
    assert.deepEqual(got, [560 - (72 + 12)]);
});

test('the download card focuses its "start download"', async () => {
    const host = w.document.getElementById('host');
    await init.call(host);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'custom', tag: 'dl', body: '<a data-transfer-download href="/f" download>start</a>' }) });
    assert.equal(w.document.activeElement, host.querySelector('[data-transfer-download]'));
    destroy.call(host);
});

test('a refused start (no job log) brings its card into view', async () => {
    const refused = w.document.createElement('div');
    refused.innerHTML = '<div class="progress-alert" role="alert"><pre>refused</pre></div>';
    w.document.body.appendChild(refused);
    notePress(w);
    below(refused.firstElementChild);
    scrolls.length = 0;
    await init.call(refused);
    assert.equal(scrolls.length, 1);
    refused.remove();
});

test('an old job whose log was replaced by a new press releases nothing', async () => {
    const host = w.document.getElementById('host');
    const saved = host.innerHTML;
    markBusy(watch(), { timeoutMs: 0 });
    await start();
    // Download pressed into the same #log: Turnstile's step replaces the log
    // before this view is torn down, and Download is the busy one now.
    const dl = w.document.createElement('form');
    dl.setAttribute('action', '/download-file');
    dl.setAttribute('data-async-target', '#host');
    dl.innerHTML = '<button type="submit">Download</button>';
    w.document.body.appendChild(dl);
    markBusy(dl, { timeoutMs: 0 });
    host.replaceChildren(w.document.createElement('div'));
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal(isBusy(dl), true, 'the old player\'s canplay is not the new job\'s end');
    clearBusy(dl);
    dl.remove();
    host.innerHTML = saved;
});

test('the download card takes no focus from a field the viewer is typing in, nor after they scrolled away', async () => {
    const host = w.document.getElementById('host');
    const search = w.document.createElement('input');
    w.document.body.appendChild(search);
    notePress(w);
    await init.call(host);
    search.focus();
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'custom', tag: 'dl', body: '<a data-transfer-download href="/f" download>start</a>' }) });
    assert.equal(w.document.activeElement, search, 'typing goes on where it was');
    destroy.call(host);
    search.blur();
    notePress(w);
    await init.call(host);
    w.dispatchEvent(new w.WheelEvent('wheel', { deltaY: 50 }));
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'custom', tag: 'dl2', body: '<a data-transfer-download href="/f" download>start</a>' }) });
    assert.notEqual(w.document.activeElement, host.querySelector('[data-transfer-download]'), 'scrolled away: left alone');
    destroy.call(host);
    search.remove();
});

test('an image preview is brought into view once it has loaded (no height before)', async () => {
    const host = w.document.getElementById('host');
    notePress(w);
    await init.call(host);
    scrolls.length = 0;
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'rendertemplate', tag: 'img', body: '<div class="wt-preview-mount"><img class="wt-preview-image" src="/p.jpg"></div>' }) });
    const el = host.querySelector('.wt-preview-mount').parentElement;
    below(el);
    host.querySelector('img').dispatchEvent(new w.Event('load'));
    assert.equal(scrolls.length, 1);
    destroy.call(host);
});

test('a newer press into the same log during its request is not released by the old job', async () => {
    // Signed in: no Turnstile step replaces the log at the press, so the old
    // job's log is still there while Download's POST is out.
    const host = w.document.getElementById('host');
    markBusy(watch(), { timeoutMs: 0 });
    await start();
    const dl = w.document.createElement('form');
    dl.setAttribute('action', '/download-file');
    dl.setAttribute('data-async-target', '#host');
    dl.innerHTML = '<button type="submit">Download</button>';
    w.document.body.appendChild(dl);
    markBusy(dl, { timeoutMs: 0 });
    w.dispatchEvent(new w.CustomEvent('player_ready'));
    assert.equal(isBusy(dl), true, 'Watch\'s player is not Download\'s end');
    clearBusy(dl);
    dl.remove();
    destroy.call(host);
});

test('a start form rendered anew while the job runs (the watched toggle) is released by that job', async () => {
    markBusy(watch(), { timeoutMs: 0 });
    const host = w.document.getElementById('host');
    host.querySelector('.progress-alert').classList.remove('hidden');
    await init.call(host);
    // lib/loadAsyncView.js: the page around the log re-rendered, its Watch a
    // new form, busy from the same press.
    const old = watch();
    const twin = old.cloneNode(true);
    old.replaceWith(twin);
    carryBusy(old, twin);
    assert.equal(isBusy(twin), true);
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'rendertemplate', tag: 'rendering action', body: '<div class="rendered-player"><video></video></div>' }) });
    assert.equal(isBusy(twin), false, 'not left spinning for the 15-minute backstop');
    destroy.call(host);
});

test('in the archive dialog the "start download" takes focus from the dialog\'s own ✕', async () => {
    const dialog = w.document.createElement('dialog');
    dialog.setAttribute('open', '');
    dialog.innerHTML = '<button id="x">✕</button><div id="dlog"><div class="progress-alert" data-async-progress-log="/l2"><div class="log-target"></div></div></div>';
    w.document.body.appendChild(dialog);
    const dlog = w.document.getElementById('dlog');
    notePress(w);
    await init.call(dlog);
    w.document.getElementById('x').focus();
    sources.at(-1).onmessage({ data: JSON.stringify({ level: 'custom', tag: 'dl', body: '<a data-transfer-download href="/f" download>start</a>' }) });
    assert.equal(w.document.activeElement, dlog.querySelector('[data-transfer-download]'));
    destroy.call(dlog);
    dialog.remove();
});

// The slow-start box (partials/file.html [data-slow-start], the log's next
// sibling): a player that has not started at 30 s says so with player-dead
// (lib/player/Player.jsx, from its element). "Taking long" and the ways on,
// the spinner going on -- a slow swarm is legitimate; "could not start" only
// for the verdict "failed", and then the running step is marked failed
// (owner, 2026-12).
async function withSlowBox(run) {
    const host = w.document.getElementById('host');
    const box = w.document.createElement('div');
    box.className = 'hidden';
    box.setAttribute('data-slow-start', '');
    box.setAttribute('data-failed-text', 'Could not start');
    box.innerHTML = '<p data-slow-title="slow">Taking long</p><p data-slow-title="failed" hidden>Could not start</p><button type="submit" form="form-stream-1">Try again</button>';
    host.after(box);
    // Each its own steps: the log host is shared with the tests above.
    host.querySelector('.log-target').textContent = '';
    try {
        return await run(host, box);
    } finally {
        destroy.call(host);
        box.remove();
    }
}
const dead = (el, verdict) => el.querySelector('video').dispatchEvent(new w.CustomEvent('player-dead', { bubbles: true, detail: { verdict } }));
const shownTitles = (box) => Array.from(box.querySelectorAll('[data-slow-title]')).filter((t) => !t.hidden).map((t) => t.textContent);
const stepLine = (progress) => progress.querySelector('[task-tag="Starting the player"]');
// The log host is shared by the tests above: only this step's verdict counts
// (its words go in by innerText, which jsdom does not lay out).
const saysFailed = (progress) => !!progress.querySelector('pre.error-summary[task-summary="Starting the player"]');

test('slow: at the verdict the box with its ways on, the spinner and the step as they were; gone once the player shows', async () => {
    await withSlowBox(async (host, box) => {
        const { progress, el } = await start();
        sources.at(-1).onmessage({ data: JSON.stringify({ level: 'inprogress', tag: 'Starting the player', message: 'Starting the player' }) });
        assert.equal(box.classList.contains('hidden'), true, 'nothing before the verdict');
        dead(el, 'slow');
        assert.equal(box.classList.contains('hidden'), false);
        assert.deepEqual(shownTitles(box), ['Taking long']);
        assert.equal(stepLine(progress).classList.contains('error'), false, 'not an error');
        assert.equal(saysFailed(progress), false);
        w.dispatchEvent(new w.CustomEvent('player_ready'));
        assert.equal(box.classList.contains('hidden'), true, 'it played after all');
    });
});

test('failed with the log in sight: the step is marked failed and the log says why; the box keeps the ways on', async () => {
    await withSlowBox(async (host, box) => {
        const { progress, el } = await start();
        sources.at(-1).onmessage({ data: JSON.stringify({ level: 'inprogress', tag: 'Starting the player', message: 'Starting the player' }) });
        dead(el, 'failed');
        assert.equal(box.classList.contains('hidden'), false);
        assert.deepEqual(shownTitles(box), [], 'said once, by the log');
        assert.equal(stepLine(progress).classList.contains('error'), true, 'the step failed');
        assert.equal(saysFailed(progress), true);
        assert.equal('transferPreparing' in progress.dataset, false, 'nothing is being prepared any more');
    });
});

test('failed once the player is shown (canplay, and no further): the box says it', async () => {
    await withSlowBox(async (host, box) => {
        const { progress, el } = await start();
        sources.at(-1).onmessage({ data: JSON.stringify({ level: 'inprogress', tag: 'Starting the player', message: 'Starting the player' }) });
        w.dispatchEvent(new w.CustomEvent('player_ready'));
        dead(el, 'failed');
        assert.equal(box.classList.contains('hidden'), false);
        assert.deepEqual(shownTitles(box), ['Could not start']);
        assert.equal(saysFailed(progress), false, 'not into a hidden log');
    });
});

test('the box goes when the player revives, and with the job: a new press', async () => {
    await withSlowBox(async (host, box) => {
        const { el } = await start();
        dead(el, 'slow');
        el.querySelector('video').dispatchEvent(new w.CustomEvent('player-revived', { bubbles: true }));
        assert.equal(box.classList.contains('hidden'), true, 'revived');
        dead(el, 'slow');
        assert.equal(box.classList.contains('hidden'), false);
        await init.call(host);
        assert.equal(box.classList.contains('hidden'), true, 'a new job in the log');
        dead(el, 'slow');
        assert.equal(box.classList.contains('hidden'), true, 'the old player is not this job\'s');
    });
});

// An in-place toggle while the player loads -- the watched mark, a rating --
// renders the card around the running log anew (lib/loadAsyncView.js
// keepJobs): the log is moved into the new markup, its view not started
// again, and the box beside it is a new element. The verdict still reaches
// the box on the page, not the one the view saw at its start.
test('the box rendered anew by an in-place toggle is the one that shows', async () => {
    const { default: loadAsyncView } = await import('../loadAsyncView.js');
    const box = (text) => `<div class="hidden" data-slow-start data-failed-text="Could not start"><p data-slow-title="slow">${text}</p><p data-slow-title="failed" hidden>Could not start</p></div>`;
    const wrap = w.document.createElement('div');
    wrap.innerHTML = `<div id="log-9"><div data-async-view><div class="progress-alert" data-async-progress-log="/log/9"><div class="log-target"></div></div></div></div>${box('Taking long')}`;
    w.document.body.appendChild(wrap);
    const log = w.document.getElementById('log-9');
    try {
        await init.call(log);
        sources.at(-1).onmessage({ data: JSON.stringify({ level: 'rendertemplate', tag: 'rendering action', body: '<div class="rendered-player"><video></video></div>' }) });
        const video = log.querySelector('video');
        const old = wrap.querySelector('[data-slow-start]');
        loadAsyncView(wrap, `<div id="log-9"></div>${box('Taking long, anew')}`, { keepJobs: true });
        assert.equal(w.document.getElementById('log-9'), log, 'the log with its job is kept');
        const fresh = wrap.querySelector('[data-slow-start]');
        assert.notEqual(fresh, old, 'the box is a new element');
        video.dispatchEvent(new w.CustomEvent('player-dead', { bubbles: true, detail: { verdict: 'slow' } }));
        assert.equal(fresh.classList.contains('hidden'), false, 'the box on the page shows');
        assert.deepEqual(shownTitles(fresh), ['Taking long, anew']);
        w.dispatchEvent(new w.CustomEvent('player_ready'));
        assert.equal(fresh.classList.contains('hidden'), true, 'and goes when the player shows');
    } finally {
        destroy.call(log);
        wrap.remove();
    }
});
