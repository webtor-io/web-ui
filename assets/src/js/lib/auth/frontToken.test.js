import test from 'node:test';
import assert from 'node:assert/strict';
import { needsSession } from './frontToken.js';

const page = (cookie, refresh = false) => ({
    cookie,
    getElementById: (id) => (refresh && id === 'auth-refresh' ? {} : null),
});

test('a guest without a front token does not start the SDK: no refresh call, no 401', () => {
    assert.equal(needsSession(page('')), false);
    assert.equal(needsSession(page('session=abc; theme=night')), false);
    // A name that only ends like it, or the cookie emptied on sign-out.
    assert.equal(needsSession(page('xsFrontToken=abc')), false);
    assert.equal(needsSession(page('sFrontToken=')), false);
});

test('a page with a front token starts it, wherever the cookie sits', () => {
    assert.equal(needsSession(page('sFrontToken=eyJ1aWQiOiJ1In0')), true);
    assert.equal(needsSession(page('session=abc; sFrontToken=eyJ1aWQiOiJ1In0; theme=night')), true);
});

test('the refresh interstitial starts it with no front token: the refresh is its job', () => {
    assert.equal(needsSession(page('', true)), true);
});

test('cookies that cannot be read are none', () => {
    const doc = { getElementById: () => null };
    Object.defineProperty(doc, 'cookie', { get() { throw new Error('blocked'); } });
    assert.equal(needsSession(doc), false);
});
