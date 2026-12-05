import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { LINK_CARD_KEYS } from './network-recovery.js';

// Node never runs the locale-filter-loader (jsx-hooks.mjs answers locale
// imports with {}), so this runs it by hand on the query the player's
// i18n.js actually writes (as lib/discover/i18n.test.js does).
const require = createRequire(import.meta.url);
const loader = require('../../../../webpack/locale-filter-loader.js');
const en = readFileSync(new URL('../../../../../locales/en.json', import.meta.url), 'utf8');

test('the player\'s locale chunk carries player.* and the link card\'s link.* keys, nothing else', () => {
    const src = readFileSync(new URL('./i18n.js', import.meta.url), 'utf8');
    const query = src.match(/\.json(\?prefix=[^`]+)`/)[1];
    const out = loader.call({ resourceQuery: query }, en);
    const keys = Object.keys(JSON.parse(out.replace(/^export default /, '').replace(/;$/, '')));
    assert.ok(keys.includes('player.streamLost'));
    for (const key of Object.values(LINK_CARD_KEYS)) assert.ok(keys.includes(key), key);
    assert.deepEqual(keys.filter((k) => !k.startsWith('player.') && !k.startsWith('link.')), []);
});
