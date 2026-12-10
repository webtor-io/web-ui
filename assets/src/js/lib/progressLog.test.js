import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;

const { redirectURL } = await import('./progressLog.js');

function host(inner, attrs = '') {
    document.body.innerHTML = `<div data-async-target="main"${attrs}>${inner}</div>`;
    return document.body.firstElementChild;
}

// A demo item's load (partials/load/progress): its file as ?file= and
// #action=stream, which the resource view presses as continue-watching's does.
test('a demo host adds its file and the stream fragment', () => {
    const el = host('<input type="hidden" name="file" value="/Dir/a b.mp4">', ' data-redirect-hash="action=stream"');
    const u = redirectURL(el, '/ru/0123456789abcdef0123456789abcdef01234567?own=t', 'https://webtor.io');
    assert.equal(u.pathname, '/ru/0123456789abcdef0123456789abcdef01234567');
    assert.equal(u.searchParams.get('own'), 't');
    assert.equal(u.searchParams.get('file'), '/Dir/a b.mp4');
    assert.equal(u.hash, '#action=stream');
});

test('any other host: its inputs as query params, no fragment', () => {
    const el = host('<input type="hidden" name="tool" value="magnet-to-torrent"><input name="nohidden" value="x">');
    const u = redirectURL(el, '/abc', 'https://webtor.io');
    assert.equal(u.search, '?tool=magnet-to-torrent');
    assert.equal(u.hash, '');
});
