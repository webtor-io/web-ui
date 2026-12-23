import { test } from 'node:test';
import assert from 'node:assert/strict';
import { impressionFromDataset, impressionKey, trackImpressions } from './impression.js';

test('dataset attributes become the event name and lower-camel props', () => {
    const { name, props } = impressionFromDataset({
        umamiImpression: 'release-sub-seen',
        umamiImpressionSource: 'resource_banner',
        umamiImpressionSeason: '3',
        asyncLayout: 'ignored',
    });
    assert.equal(name, 'release-sub-seen');
    assert.deepEqual(props, { source: 'resource_banner', season: '3' });
});

test('key is order-independent', () => {
    assert.equal(impressionKey('e', { a: '1', b: '2' }), impressionKey('e', { b: '2', a: '1' }));
});

function el(dataset) {
    return {
        dataset, hidden: false, parent: null, matches: () => true, querySelectorAll: () => [],
        closest(s) {
            const flag = { '[hidden]': 'hidden', '[data-hint-hidden]': 'hintHidden' }[s];
            for (let n = this; n; n = n.parent) if (n[flag]) return n;
            return null;
        },
    };
}

// A Map behind getItem/setItem on globalThis.sessionStorage, removed after the test.
function memoryStorage(t) {
    const m = new Map();
    const store = { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) };
    Object.defineProperty(globalThis, 'sessionStorage', { value: store, configurable: true, writable: true });
    t.after(() => { delete globalThis.sessionStorage; });
    return store;
}

test('same offer re-rendered is one impression; a different offer is another', () => {
    const calls = [];
    const umami = { track: (n, p) => calls.push([n, p]) };
    const registry = new Set();
    const banner = el({ umamiImpression: 'release-sub-seen', umamiImpressionSource: 'resource_banner' });
    assert.equal(trackImpressions(banner, umami, registry), 1);
    assert.equal(trackImpressions(banner, umami, registry), 0);
    const other = el({ umamiImpression: 'release-sub-seen', umamiImpressionSource: 'empty_streams' });
    assert.equal(trackImpressions(other, umami, registry), 1);
    assert.deepEqual(calls.map(([, p]) => p.source), ['resource_banner', 'empty_streams']);
});

test('no umami, no root, no name: nothing happens', () => {
    assert.equal(trackImpressions(null, { track() { throw new Error('must not track'); } }, new Set()), 0);
    assert.equal(trackImpressions(el({}), undefined, new Set()), 0);
    assert.equal(trackImpressions(el({ umamiImpressionSource: 'x' }), { track() { throw new Error('nameless'); } }, new Set()), 0);
});

test('a visit-scoped block counts once per visit, across page loads; an unscoped one once per page load', (t) => {
    const store = memoryStorage(t);
    const calls = [];
    const umami = { track: (n, p) => calls.push([n, p]) };
    const offer = el({ umamiImpression: 'reward-offered', umamiImpressionKind: 'vault', umamiImpressionSurface: 'profile', impressionScope: 'visit' });
    const legacy = el({ umamiImpression: 'release-sub-seen', umamiImpressionSource: 'resource_banner' });
    legacy.hidden = true; // the hidden rule is the visit scope's; old blocks count as before
    assert.equal(trackImpressions(offer, umami, new Set()), 1);
    assert.deepEqual(calls[0], ['reward-offered', { kind: 'vault', surface: 'profile' }]); // scope is not a property
    assert.equal(store.getItem('imp:reward-offered|kind=vault&surface=profile'), '1');
    assert.equal(trackImpressions(offer, umami, new Set()), 0); // new page load, same visit
    assert.equal(trackImpressions(legacy, umami, new Set()), 1);
    assert.equal(trackImpressions(legacy, umami, new Set()), 1); // old blocks: once per page load, as before
});

test('a hidden visit-scoped block counts once it is shown', (t) => {
    memoryStorage(t);
    const umami = { track() {} };
    const registry = new Set();
    const hint = el({ umamiImpression: 'next-step-shown', umamiImpressionStep: 'save', umamiImpressionSurface: 'download', impressionScope: 'visit' });
    hint.hidden = true;
    assert.equal(trackImpressions(hint, umami, registry), 0);
    hint.hidden = false;
    assert.equal(trackImpressions(hint, umami, registry), 1);
    // hidden on the block's root (data-hint), the impression on an inner element
    const inner = el({ umamiImpression: 'reward-offered', umamiImpressionKind: 'vault', umamiImpressionSurface: 'context', impressionScope: 'visit' });
    inner.parent = { hidden: true };
    assert.equal(trackImpressions(inner, umami, registry), 0);
    inner.parent.hidden = false;
    assert.equal(trackImpressions(inner, umami, registry), 1);
});

test('without sessionStorage a visit-scoped block counts once per page load', (t) => {
    Object.defineProperty(globalThis, 'sessionStorage', { get() { throw new Error('SecurityError'); }, configurable: true });
    t.after(() => { delete globalThis.sessionStorage; });
    const umami = { track() {} };
    const registry = new Set();
    const offer = el({ umamiImpression: 'reward-offered', umamiImpressionKind: 'stremio', impressionScope: 'visit' });
    assert.equal(trackImpressions(offer, umami, registry), 1);
    assert.equal(trackImpressions(offer, umami, registry), 0);
    assert.equal(trackImpressions(offer, umami, new Set()), 1);
});

test('a sessionStorage that reads but cannot write still fires once per page load', (t) => {
    const store = { getItem: () => null, setItem() { throw new Error('QuotaExceededError'); } };
    Object.defineProperty(globalThis, 'sessionStorage', { value: store, configurable: true, writable: true });
    t.after(() => { delete globalThis.sessionStorage; });
    const umami = { track() {} };
    const registry = new Set();
    const offer = el({ umamiImpression: 'reward-offered', umamiImpressionKind: 'stremio', impressionScope: 'visit' });
    assert.doesNotThrow(() => trackImpressions(offer, umami, registry));
    assert.equal(trackImpressions(offer, umami, registry), 0);
    assert.equal(trackImpressions(offer, umami, new Set()), 1);
});

test('an arbiter-hidden block is not counted, whatever its scope', (t) => {
    memoryStorage(t);
    const umami = { track() {} };
    for (const scope of [undefined, 'visit']) {
        const banner = el({ umamiImpression: 'release-sub-seen', umamiImpressionSource: `banner-${scope}`, impressionScope: scope });
        banner.hintHidden = true;
        const registry = new Set();
        assert.equal(trackImpressions(banner, umami, registry), 0);
        assert.equal(registry.size, 0, 'not remembered: shown later, it counts');
        banner.hintHidden = false;
        assert.equal(trackImpressions(banner, umami, registry), 1);
    }
});
