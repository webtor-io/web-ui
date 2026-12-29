import test from 'node:test';
import assert from 'node:assert/strict';
import { videoEndProps } from './video-end.js';

test('watched: tenths of the duration, rounded, 0..100', () => {
    const w = (played, duration) => videoEndProps({ kind: 'film', next: null, played, duration }).watched;
    assert.equal(w(45, 45), 100);
    assert.equal(w(22, 45), 50);
    assert.equal(w(1, 45), 0);
    assert.equal(w(0, 45), 0, 'dragged to the end');
    assert.equal(w(60, 45), 100, 'a part played twice');
});

test('kind: a demo stays a demo, for the rest the player\'s next file decides', () => {
    const kind = (k, next) => videoEndProps({ kind: k, next, played: 1, duration: 2 }).kind;
    const next = { itemId: 'i2', path: 'ep2.mkv' };
    assert.equal(kind('demo', next), 'demo');
    assert.equal(kind('demo', null), 'demo');
    assert.equal(kind('film', next), 'episode');
    assert.equal(kind('last-episode', next), 'episode');
    assert.equal(kind('film', null), 'film');
    assert.equal(kind('last-episode', null), 'last-episode');
    assert.equal(kind('episode', null), 'last-episode', 'the card of the file before it');
});

test('no event without a kind or a duration', () => {
    for (const [kind, duration] of [['', 10], ['film', 0], ['film', -1], ['film', NaN], ['film', Infinity], ['film', undefined]]) {
        assert.equal(videoEndProps({ kind, next: null, played: 5, duration }), null, `${kind} ${duration}`);
    }
});
