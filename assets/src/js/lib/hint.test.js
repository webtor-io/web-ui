import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';
import { pick, settleHints, offerHint, isDismissed, withdrawHint } from './hint.js';

// The candidates as their templates mark them.
const STRIP = '<div data-hint="strip" data-dismiss-key="gift-ended-dismissed" data-umami-impression="gift-ended-shown"></div>';
const ONBOARDING = '<div id="onboarding-checklist" data-hint="onboarding"></div>';
const RELEASE_SUB = '<div id="release-subscribe-banner" data-hint="release-sub"></div>';
const REWARD = '<div data-hint="reward" data-dismiss-key="reward-fading-dismissed" hidden data-umami-impression="reward-offered"></div>';
const step = (name, attrs = '') => `<div data-step="${name}" data-umami-impression="next-step-shown" data-umami-impression-step="${name}"
    data-umami-impression-surface="download" data-umami-impression-arm="treatment" data-impression-scope="visit"${attrs}></div>`;
const NEXT_STEP = `<div data-hint="next-step" data-dismiss-key="next-step-download-save-dismissed" hidden>${step('save')}${step('sign-in', ' hidden')}</div>`;
const SHOWN_SAVE = ['next-step-shown', { step: 'save', surface: 'download', arm: 'treatment' }];

// One page load. visit: the strongest kind this tab has already shown;
// dismissed: keys in localStorage; blocked: storages that throw on access. The
// visit scope of lib/impression.js reads globalThis.sessionStorage, so the
// page's own is put there.
function page(t, html, { oneHint = true, visit, dismissed = [], hash = '', blocked = [] } = {}) {
    const win = new JSDOM(`<!doctype html><main id="main">${html}</main>`, { url: `https://webtor.example/${hash}` }).window;
    if (visit) win.sessionStorage.setItem('hint-visit', visit);
    for (const key of dismissed) win.localStorage.setItem(key, String(Date.now()));
    for (const area of blocked) {
        Object.defineProperty(win, area, { get() { throw new Error('SecurityError'); }, configurable: true });
    }
    Object.defineProperty(globalThis, 'sessionStorage', { get: () => win.sessionStorage, configurable: true });
    t.after(() => { delete globalThis.sessionStorage; });
    win._oneHint = oneHint;
    const calls = [];
    win.umami = { track: (name, props) => calls.push([name, props]) };
    const doc = win.document;
    const el = (kind) => doc.querySelector(`[data-hint="${kind}"]`);
    const visible = () => [...doc.querySelectorAll('[data-hint]')].filter((e) => !e.closest('[hidden]')).map((e) => e.dataset.hint);
    return { win, doc, calls, el, visible, visitKind: () => win.sessionStorage.getItem('hint-visit') };
}

const isShown = (el) => !el.hidden && el.hasAttribute('data-hint-shown') && !el.hasAttribute('data-hint-hidden');
const isHidden = (el) => el.hidden && el.hasAttribute('data-hint-hidden') && !el.hasAttribute('data-hint-shown');

test('pick: the order of kinds, DOM order within a kind', () => {
    assert.equal(pick([{ kind: 'onboarding' }, { kind: 'strip' }, { kind: 'release-sub' }], null), 2);
    assert.equal(pick([{ kind: 'release-sub' }, { kind: 'reward' }, { kind: 'next-step' }], null), 2);
    assert.equal(pick([{ kind: 'strip' }, { kind: 'strip' }], null), 0);
    assert.equal(pick([{ kind: 'mistyped' }, { kind: 'strip' }], null), 1);
    assert.equal(pick([], null), -1);
});

test('pick: nothing weaker than the visit has shown; shown stays; dismissed never wins', () => {
    assert.equal(pick([{ kind: 'strip' }, { kind: 'onboarding' }], 'onboarding'), 0);
    assert.equal(pick([{ kind: 'strip' }], 'strip'), 0);
    assert.equal(pick([{ kind: 'strip' }], 'release-sub'), -1);
    assert.equal(pick([{ kind: 'onboarding' }], 'mistyped'), 0);
    assert.equal(pick([{ kind: 'release-sub' }, { kind: 'strip', shown: true }], null), 1);
    assert.equal(pick([{ kind: 'release-sub' }, { kind: 'strip', shown: true }], 'reward'), 1);
    assert.equal(pick([{ kind: 'strip', dismissed: true }, { kind: 'onboarding' }], null), 1);
    assert.equal(pick([{ kind: 'strip', shown: true, dismissed: true }], null), -1);
});

test('off: nothing is hidden, a candidate shows and counts itself', (t) => {
    const p = page(t, ONBOARDING + STRIP + NEXT_STEP, { oneHint: false });
    settleHints(p.doc);
    assert.deepEqual(p.visible(), ['onboarding', 'strip']);
    assert.equal(offerHint(p.el('next-step')), true);
    assert.deepEqual(p.visible(), ['onboarding', 'strip', 'next-step']);
    assert.equal(p.doc.querySelector('[data-hint-shown], [data-hint-hidden]'), null);
    assert.equal(p.visitKind(), null);
    assert.deepEqual(p.calls, [SHOWN_SAVE]);
});

test('on: one static candidate, and the visit remembers its kind', (t) => {
    // The home page's order: the checklist stands above the strip.
    const p = page(t, ONBOARDING + STRIP);
    settleHints(p.doc);
    assert.ok(isShown(p.el('strip')));
    assert.ok(isHidden(p.el('onboarding')));
    assert.equal(p.visitKind(), 'strip');
    assert.deepEqual(p.calls, [], 'a static candidate counts itself');

    const next = page(t, ONBOARDING, { visit: 'strip' });
    settleHints(next.doc);
    assert.ok(isHidden(next.el('onboarding')));
    assert.equal(next.visitKind(), 'strip');

    const unknown = page(t, ONBOARDING, { visit: 'mistyped' });
    settleHints(unknown.doc);
    assert.ok(isShown(unknown.el('onboarding')));
    assert.equal(unknown.visitKind(), 'onboarding');
});

test('on: a stronger kind may come later in the visit, a weaker one may not', (t) => {
    const p = page(t, ONBOARDING);
    const open = (html) => {
        p.doc.getElementById('main').innerHTML = html;
        settleHints(p.doc);
    };
    settleHints(p.doc);
    assert.equal(p.visitKind(), 'onboarding');
    open(RELEASE_SUB);
    assert.ok(isShown(p.el('release-sub')));
    assert.equal(p.visitKind(), 'release-sub');
    open(ONBOARDING);
    assert.ok(isHidden(p.el('onboarding')));
    assert.equal(p.visitKind(), 'release-sub');
});

test('on: what is shown stays when a stronger candidate arrives', (t) => {
    const p = page(t, STRIP);
    settleHints(p.doc);
    p.doc.getElementById('main').insertAdjacentHTML('afterbegin', RELEASE_SUB);
    settleHints(p.doc);
    assert.ok(isShown(p.el('strip')));
    assert.ok(isHidden(p.el('release-sub')));
});

test('on: with nothing new on the page nothing changes', (t) => {
    const p = page(t, STRIP);
    settleHints(p.doc);
    // Closed in another tab: it does not vanish here under the viewer's eyes.
    p.win.localStorage.setItem('gift-ended-dismissed', String(Date.now()));
    settleHints(p.doc);
    assert.ok(isShown(p.el('strip')));
});

test('the block the address names wins, but does not push out a shown one', (t) => {
    const hash = '#onboarding-checklist';
    const p = page(t, STRIP + ONBOARDING, { hash, visit: 'strip' });
    settleHints(p.doc);
    assert.ok(isShown(p.el('onboarding')));
    assert.ok(isHidden(p.el('strip')));
    assert.equal(p.visitKind(), 'strip', 'a weaker kind does not lower the visit');

    const late = page(t, STRIP, { hash });
    settleHints(late.doc);
    late.doc.getElementById('main').insertAdjacentHTML('beforeend', ONBOARDING);
    settleHints(late.doc);
    assert.ok(isShown(late.el('strip')));
    assert.ok(isHidden(late.el('onboarding')));

    // The strips have no id: an address without a fragment names nothing.
    const plain = page(t, STRIP + RELEASE_SUB);
    settleHints(plain.doc);
    assert.deepEqual(plain.visible(), ['release-sub']);

    const closed = page(t, ONBOARDING + STRIP.replace('<div', '<div id="gift"'), { hash: '#gift', dismissed: ['gift-ended-dismissed'] });
    settleHints(closed.doc);
    assert.deepEqual(closed.visible(), ['onboarding']);
});

test('a dismissed candidate is hidden and never offered', (t) => {
    const p = page(t, ONBOARDING + STRIP, { dismissed: ['gift-ended-dismissed'] });
    assert.equal(isDismissed(p.el('strip')), true);
    assert.equal(isDismissed(p.el('onboarding')), false, 'no key: nothing to dismiss');
    settleHints(p.doc);
    assert.ok(isHidden(p.el('strip')));
    assert.ok(isShown(p.el('onboarding')));

    for (const oneHint of [true, false]) {
        const { el, calls } = page(t, NEXT_STEP, { oneHint, dismissed: ['next-step-download-save-dismissed'] });
        assert.equal(offerHint(el('next-step')), false);
        assert.ok(el('next-step').hidden);
        assert.deepEqual(calls, []);
    }
});

test('a closed hint does not hold the place, and goes when another one comes', (t) => {
    // Its own × (lib/promoBanner.js) hides it with a style, not with `hidden`;
    // closed in another tab, it still stands here and only the key says so.
    for (const here of [false, true]) {
        const p = page(t, STRIP + REWARD);
        settleHints(p.doc);
        assert.equal(offerHint(p.el('reward')), false);
        if (here) p.el('strip').style.display = 'none';
        p.win.localStorage.setItem('gift-ended-dismissed', String(Date.now()));
        assert.equal(offerHint(p.el('reward')), true);
        assert.deepEqual(p.visible(), ['reward']);
    }
});

test('a candidate that left the page is not shown', (t) => {
    for (const oneHint of [true, false]) {
        const p = page(t, STRIP + NEXT_STEP, { oneHint });
        settleHints(p.doc);
        const visit = p.visitKind();
        const card = p.el('next-step');
        card.remove();
        assert.equal(offerHint(card), false);
        assert.deepEqual(p.visible(), ['strip']);
        assert.equal(p.visitKind(), visit);
        assert.deepEqual(p.calls, []);
    }
});

test('a candidate inside a candidate is its re-render, not a second hint', (t) => {
    const p = page(t, RELEASE_SUB);
    settleHints(p.doc);
    const outer = p.el('release-sub');
    outer.innerHTML = RELEASE_SUB;
    settleHints(p.doc);
    const inner = outer.firstElementChild;
    assert.ok(isShown(outer));
    assert.equal(inner.hidden, false);
    assert.ok(!inner.hasAttribute('data-hint-shown') && !inner.hasAttribute('data-hint-hidden'));
});

test('a dynamic candidate drawn again inside its root is the same block', (t) => {
    // Drawn again while it is shown, and before it has asked.
    for (const oneHint of [true, false]) for (const asked of [true, false]) {
        const p = page(t, REWARD + '<div data-hint="strip" hidden></div>', { oneHint });
        const root = p.el('reward');
        if (asked) assert.equal(offerHint(root), true);
        root.innerHTML = REWARD;
        const inner = root.firstElementChild;
        assert.equal(offerHint(inner), true);
        assert.deepEqual(p.visible(), ['reward', 'reward']);
        assert.equal(p.calls.length, 1);
        if (oneHint) assert.ok(isShown(root) && !inner.hasAttribute('data-hint-shown'));
        // The block goes as a whole: an empty root must not hold the place.
        withdrawHint(inner);
        assert.ok(root.hidden && inner.hidden);
        p.win.sessionStorage.clear();
        assert.equal(offerHint(p.el('strip')), true);
        assert.deepEqual(p.visible(), ['strip']);
    }
});

test('next-step pushes the shown candidate out; reward waits for a free slot', (t) => {
    const p = page(t, STRIP + REWARD + NEXT_STEP);
    settleHints(p.doc);
    assert.deepEqual(p.visible(), ['strip'], 'what has not asked yet is not in play');
    assert.equal(offerHint(p.el('reward')), false);
    assert.ok(p.el('reward').hidden);
    assert.equal(offerHint(p.el('next-step')), true);
    assert.ok(isShown(p.el('next-step')));
    assert.ok(isHidden(p.el('strip')));
    assert.equal(p.visitKind(), 'next-step');

    for (const visit of [undefined, 'strip']) {
        const free = page(t, REWARD, { visit });
        assert.equal(offerHint(free.el('reward')), true);
        assert.ok(isShown(free.el('reward')));
        assert.equal(free.visitKind(), 'reward');
    }

    // Nothing visible: only what the visit has shown is against it.
    const after = page(t, REWARD, { visit: 'next-step' });
    assert.equal(offerHint(after.el('reward')), false);
    assert.ok(after.el('reward').hidden);
    assert.deepEqual(after.calls, []);
});

test('a candidate pushed out and offered again carries no mark of the hidden', (t) => {
    // Without sessionStorage: otherwise nothing weaker follows next-step.
    const p = page(t, REWARD + NEXT_STEP, { blocked: ['sessionStorage'] });
    offerHint(p.el('reward'));
    offerHint(p.el('next-step'));
    assert.ok(isHidden(p.el('reward')));
    withdrawHint(p.el('next-step'));
    assert.ok(p.el('next-step').hidden && !p.el('next-step').hasAttribute('data-hint-shown'));
    assert.equal(offerHint(p.el('reward')), true);
    assert.ok(isShown(p.el('reward')));
});

// Must run after 'off: …', which counted the same key: a registry kept in
// the module would already hold it.
test('offerHint counts what it shows, once per visit', (t) => {
    const p = page(t, NEXT_STEP);
    assert.equal(offerHint(p.el('next-step')), true);
    assert.deepEqual(p.calls, [SHOWN_SAVE], 'the hidden step is not counted');
    assert.equal(offerHint(p.el('next-step')), true);
    assert.equal(p.calls.length, 1);
    // The card goes on to its next step and offers itself again.
    p.doc.querySelector('[data-step="save"]').hidden = true;
    p.doc.querySelector('[data-step="sign-in"]').hidden = false;
    assert.equal(offerHint(p.el('next-step')), true);
    assert.deepEqual(p.calls.map(([, { step: s }]) => s), ['save', 'sign-in']);
});

test('two copies of the module on a page keep one state', async (t) => {
    const other = await import('./hint.js?copy');
    assert.notEqual(other.offerHint, offerHint);
    const p = page(t, STRIP + NEXT_STEP + REWARD);
    settleHints(p.doc);
    other.settleHints(p.doc);
    assert.equal(other.offerHint(p.el('reward')), false);
    assert.equal(other.offerHint(p.el('next-step')), true);
    assert.deepEqual(p.visible(), ['next-step']);

    const free = page(t, REWARD);
    offerHint(free.el('reward'));
    other.offerHint(free.el('reward'));
    assert.equal(free.calls.length, 1, 'once per page load, whichever copy asks');
});

test('storage that throws: the arbiter still picks one', (t) => {
    const p = page(t, ONBOARDING + STRIP + NEXT_STEP, { blocked: ['sessionStorage', 'localStorage'] });
    assert.throws(() => p.win.localStorage, /SecurityError/);
    settleHints(p.doc);
    assert.deepEqual(p.visible(), ['strip']);
    assert.equal(offerHint(p.el('next-step')), true);
    assert.deepEqual(p.visible(), ['next-step']);
    assert.deepEqual(p.calls, [SHOWN_SAVE]);
});

// The body is hidden until layout.js shows it, so the first decision is made
// before the first paint. The listener for later ones comes before the views
// start: an offer made next to a block not yet settled is refused.
test('layout.js settles the hints before it shows the body', () => {
    const src = readFileSync(new URL('../app/layout.js', import.meta.url), 'utf8');
    const settle = src.indexOf('settleHints(document);'); // the first decision, not the listener
    assert.ok(settle > 0 && settle < src.indexOf("document.body.style.display = 'flex'"));
    assert.match(src, /addEventListener\('async', \(\) => settleHints\(document\)\)/);
    const listener = src.indexOf("addEventListener('async', () => settleHints");
    assert.ok(listener < src.indexOf('initAsyncView();'));
    // Registered first: a first decision that throws still leaves the listener.
    assert.ok(listener < settle);
});

// "Stop notifying" answers with the whole banner inside the subscribed card:
// the candidate is the inner one, and the card around it has no mark to hide
// by. style.css takes it away; its selector is run here on what the arbiter
// leaves.
test('the card around a hidden season offer goes with it', (t) => {
    const css = readFileSync(new URL('../../styles/style.css', import.meta.url), 'utf8');
    const selector = css.match(/^(#release-subscribe-banner:has\(.*?)\s*\{\s*display: none;/m)?.[1];
    assert.ok(selector, 'the rule is in style.css');
    const html = `<div id="release-subscribe-banner">${RELEASE_SUB}</div>`;

    const refused = page(t, html, { visit: 'next-step' });
    settleHints(refused.doc);
    assert.ok(refused.doc.querySelector('main > div').matches(selector));

    const shown = page(t, html);
    settleHints(shown.doc);
    assert.equal(shown.doc.querySelector(selector), null);
});
