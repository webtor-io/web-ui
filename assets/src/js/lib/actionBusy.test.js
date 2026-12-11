import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;

const { BUSY_MAX_MS, awaitHuman, clearBusy, clearBusyFor, isActionForm, isBusy, markBusy, countBusyPress, resubmit } = await import('./actionBusy.js');

function card({ action = '/ru/stream-video', label = 'Смотреть' } = {}) {
    document.body.innerHTML = `
        <div class="card">
            <form class="stream" action="${action}" method="post" data-async-target="#log-1" >
                <input type="hidden" name="resource-id" value="res">
                <button type="submit" class="btn btn-soft"><svg class="icon"></svg>${label}</button>
            </form>
            <form class="download" action="/ru/download-file" method="post" data-async-target="#log-1" >
                <button type="submit">Скачать</button>
            </form>
            <div id="log-1"><div class="progress-alert"><div class="log-target"></div></div></div>
        </div>`;
    return {
        stream: document.querySelector('form.stream'),
        download: document.querySelector('form.download'),
        btn: document.querySelector('form.stream button'),
        logTarget: document.querySelector('#log-1 .log-target'),
    };
}

test('only the six job-start endpoints are treated as action forms', () => {
    const p = card();
    assert.equal(isActionForm(p.stream), true);
    assert.equal(isActionForm(p.download), true);
    // File info is a job start too: export, then the probe.
    card({ action: '/ru/file-info' });
    assert.equal(isActionForm(document.querySelector('form.stream')), true);
    // The watched toggle and friends answer instantly: a busy state would
    // only flash.
    card({ action: '/ru/user-video-status/mark' });
    assert.equal(isActionForm(document.querySelector('form.stream')), false);
    assert.equal(isActionForm(null), false);
});

test('a busy button keeps its label, gains a spinner, and cannot be pressed again', () => {
    const p = card();
    assert.equal(markBusy(p.stream, { timeoutMs: 50 }), true);
    assert.equal(isBusy(p.stream), true);
    // Dimmed, not disabled: the button is working, not refusing.
    assert.equal(p.btn.classList.contains('btn-busy'), true);
    assert.equal(p.btn.disabled, false, 'never the disabled attribute');
    assert.equal(p.btn.getAttribute('aria-busy'), 'true');
    assert.equal(p.btn.getAttribute('aria-disabled'), 'true');
    // The label stays what it was -- it is what says which of the two
    // buttons was pressed -- and a spinner joins it, first.
    assert.match(p.btn.textContent, /Смотреть/);
    // The spinner takes the icon's place rather than standing next to it.
    assert.ok(p.btn.querySelector('.loading-spinner'), 'with a spinner');
    assert.equal(p.btn.querySelector('svg.icon'), null, 'the icon steps aside');
    assert.equal(p.btn.firstElementChild.className.includes('loading-spinner'), true, 'in its place');
    // A second press changes nothing -- and does not lose the original label.
    assert.equal(markBusy(p.stream, { timeoutMs: 50 }), false);
    assert.match(p.btn.dataset.busyLabel, /Смотреть/);
    // The other button of the same card is untouched: changing your mind is
    // not a double press.
    assert.equal(isBusy(p.download), false);
    assert.equal(p.download.querySelector('button').classList.contains('btn-busy'), false);

    clearBusy(p.stream);
    assert.equal(isBusy(p.stream), false);
    assert.equal(p.btn.classList.contains('btn-busy'), false);
    assert.match(p.btn.textContent, /Смотреть/);
    assert.ok(p.btn.querySelector('svg.icon'), 'the icon comes back with the label');
    assert.equal(p.btn.querySelector('.loading-spinner'), null);
    assert.equal(p.btn.hasAttribute('aria-busy'), false);
    assert.equal(p.btn.hasAttribute('aria-disabled'), false);
});

test("the job log releases the button that started it, from anywhere inside the target", () => {
    const p = card();
    markBusy(p.stream, { timeoutMs: 50 });
    assert.equal(clearBusyFor(p.logTarget), true, 'walks up to #log-1');
    assert.equal(isBusy(p.stream), false);
    // Nothing to release, and nothing thrown.
    assert.equal(clearBusyFor(p.logTarget), false);
    assert.equal(clearBusyFor(document.body), false);
});

test('the safety timeout ends a busy state nobody else ended', async () => {
    const p = card();
    markBusy(p.stream, { timeoutMs: 20 });
    assert.equal(isBusy(p.stream), true);
    await new Promise((r) => setTimeout(r, 50));
    assert.equal(isBusy(p.stream), false, 'a job that died quietly must not leave a dead button');
    assert.equal(p.btn.classList.contains('btn-busy'), false);
    // Long by default: a stream job may legitimately run for minutes.
    assert.ok(BUSY_MAX_MS >= 10 * 60 * 1000);
});

test('clearing a form that was never busy is a no-op', () => {
    const p = card();
    assert.equal(clearBusy(p.stream), false);
    assert.equal(p.btn.classList.contains('btn-busy'), false);
});

test('a job log in another bundle releases the button that started it', async () => {
    // The real shape of the 2026-09-20 bug: async.js marks the form busy from
    // the page entry, progressLog.js clears it from a lazy chunk, and webpack
    // hands each of them its own copy of this module. A second import under a
    // different specifier is the same split here -- two instances, no shared
    // module state between them. The DOM is what they have in common, so the
    // register lives there.
    const other = await import('./actionBusy.js?bundle=two');
    const p = card();
    assert.equal(markBusy(p.stream, { timeoutMs: 50 }), true);
    assert.equal(other.clearBusyFor(p.logTarget), true, 'the other copy finds it');
    assert.equal(isBusy(p.stream), false, 'and this copy agrees it is done');
    assert.equal(p.btn.querySelector('.loading'), null, 'spinner gone');
    assert.equal(p.btn.querySelector('svg.icon') !== null, true, 'icon back');
});

test('a second job into the same log container releases the first button', () => {
    // Watch is working; the viewer presses Download, whose response replaces
    // the log in #log-1. Nothing will ever report the end of the first job
    // to this page again, so its button must not be left spinning.
    const p = card();
    assert.equal(markBusy(p.stream, { timeoutMs: 50 }), true);
    assert.equal(markBusy(p.download, { timeoutMs: 50 }), true);
    assert.equal(isBusy(p.stream), false, 'the orphaned button is released');
    assert.equal(isBusy(p.download), true);
    // And the job log now releases the one that is actually running.
    assert.equal(clearBusyFor(p.logTarget), true);
    assert.equal(isBusy(p.download), false);
});

test('a press on a working button is counted once per busy spell, and nothing else is', () => {
    const events = [];
    window.umami = { track: (name, data) => events.push([name, data]) };
    const p = card();
    // As lib/async.js binds it: on the form itself (iOS sends no click
    // otherwise).
    p.stream.addEventListener('click', countBusyPress);
    const press = (el) => el.dispatchEvent(new window.MouseEvent('click', { bubbles: true }));

    // Idle: a click on the form (or its button) is not a busy press.
    press(p.stream);
    press(p.btn);
    assert.equal(events.length, 0);

    // .btn-busy takes the pointer off the button, so the press lands on the
    // form: that is what counts.
    markBusy(p.stream, { timeoutMs: 50 });
    press(p.stream);
    assert.deepEqual(events, [['busy-press', { action: 'stream-video', wait: 0 }]]);
    press(p.stream);
    assert.equal(events.length, 1, 'once per spell, however many presses');

    // The next job's spell counts again.
    clearBusy(p.stream);
    markBusy(p.stream, { timeoutMs: 50 });
    press(p.stream);
    assert.equal(events.length, 2);
    clearBusy(p.stream);
    delete window.umami;
});

test('a restart the player makes on its own is no press: it re-arms no reveal', () => {
    const p = card();
    markBusy(p.stream, { timeoutMs: 50 });
    const pressed = window.__reveal.pressAt;
    assert.ok(pressed > 0, 'a press is noted');
    clearBusy(p.stream);
    p.stream.addEventListener('submit', (e) => { e.preventDefault(); markBusy(p.stream, { timeoutMs: 50 }); }, { once: true });
    resubmit(p.stream);
    assert.equal(isBusy(p.stream), true, 'the restart went out and is busy');
    assert.equal(window.__reveal.pressAt, pressed, 'but noted no press');
    clearBusy(p.stream);
});

test('a card\'s retry inside the log marks the page\'s start form for that log too; the job\'s end releases both', () => {
    const p = card();
    const cardForm = document.createElement('form');
    cardForm.setAttribute('action', '/ru/stream-video');
    cardForm.setAttribute('data-async-target', '#log-1');
    cardForm.innerHTML = '<button type="submit">Try again</button>';
    p.logTarget.appendChild(cardForm);
    assert.equal(markBusy(cardForm, { timeoutMs: 0 }), true);
    assert.equal(isBusy(p.stream), true, 'Watch says the job is running');
    assert.equal(isBusy(p.download), false, 'another endpoint is not this job');
    // The response replaces the log, the card's form with it.
    cardForm.remove();
    assert.equal(clearBusyFor(p.logTarget), true);
    assert.equal(isBusy(p.stream), false);
});

// A Turnstile checkbox waiting for the viewer (lib/turnstileAction.js): the
// button stops spinning, stays inactive. Released while it waits (the
// backstop, another press into the same log), the form keeps no trace of it:
// a stale mark made the next check's awaitHuman a no-op, spinner and all.
test('awaiting the viewer: icon back, still inactive; released, nothing of it stays', () => {
    const p = card();
    assert.equal(awaitHuman(p.stream), false, 'not busy: nothing to wait on');
    markBusy(p.stream, { timeoutMs: 50 });
    assert.equal(awaitHuman(p.stream), true);
    assert.ok('awaitHuman' in p.stream.dataset);
    assert.ok(p.btn.querySelector('svg.icon') && !p.btn.querySelector('.loading-spinner'));
    assert.equal(p.btn.getAttribute('aria-disabled'), 'true');
    assert.equal(p.btn.classList.contains('btn-busy'), true);
    assert.equal(p.btn.hasAttribute('aria-busy'), false);
    clearBusy(p.stream);
    assert.equal('awaitHuman' in p.stream.dataset, false);
    markBusy(p.stream, { timeoutMs: 50 });
    assert.equal(awaitHuman(p.stream), true, 'the next check waits the same way');
    assert.equal(awaitHuman(p.stream, false), true);
    assert.ok(p.btn.querySelector('.loading-spinner') && !p.btn.querySelector('svg.icon'));
    clearBusy(p.stream);
    assert.match(p.btn.innerHTML, /<svg class="icon"><\/svg>Смотреть/, 'the button as it was');
});
