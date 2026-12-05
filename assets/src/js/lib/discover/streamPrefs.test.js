import test from 'node:test';
import assert from 'node:assert/strict';

globalThis.__SUPPORTED_LOCALES__ = ['en', 'ru'];
globalThis.document = { documentElement: { lang: 'en' } };

const { getStreamPrefs, hasPrefs, resolutionOf, matchesPrefs, noneMatchPrefs, streamFields } =
    await import('./streamPrefs.js');

function withPrefs(prefs, fn) {
    globalThis.window = { _streamPrefs: prefs };
    try {
        return fn(getStreamPrefs());
    } finally {
        globalThis.window = {};
    }
}

test('preferences come from the page bootstrap, with the language resolved', () => {
    withPrefs({ resolutions: ['1080p', '720p'], language: 'ru' }, (p) => {
        assert.deepEqual(p.resolutions, ['1080p', '720p']);
        assert.equal(p.language, 'ru');
        // The setting is a code; stream titles yield display names.
        assert.equal(p.languageName, 'Russian');
        assert.equal(hasPrefs(p), true);
    });
});

test('an absent bootstrap is no preference at all', () => {
    globalThis.window = {};
    const p = getStreamPrefs();
    assert.deepEqual(p.resolutions, []);
    assert.equal(hasPrefs(p), false);
});

test('resolution labels map onto the vocabulary the profile uses', () => {
    assert.equal(resolutionOf({ labels: ['4K', 'HDR'] }), '4k');
    assert.equal(resolutionOf({ labels: ['2160p'] }), '4k');
    assert.equal(resolutionOf({ labels: ['1080p', 'WEB-DL'] }), '1080p');
    assert.equal(resolutionOf({ labels: ['720p'] }), '720p');
    // Anything unplaceable is "other", which the profile offers as a choice.
    assert.equal(resolutionOf({ labels: ['BluRay'] }), 'other');
    assert.equal(resolutionOf({}), 'other');
});

test('a stream has to satisfy both halves', () => {
    withPrefs({ resolutions: ['1080p'], language: 'ru' }, (p) => {
        assert.equal(matchesPrefs({ labels: ['1080p'] }, ['Show\n🇷🇺'], p), true);
        assert.equal(matchesPrefs({ labels: ['4K'] }, ['Show\n🇷🇺'], p), false);
        assert.equal(matchesPrefs({ labels: ['1080p'] }, ['Show\n🇬🇧'], p), false);
    });
});

test('no preferences means everything matches', () => {
    withPrefs({}, (p) => {
        assert.equal(matchesPrefs({ labels: ['4K'] }, ['Show.GERMAN'], p), true);
        assert.equal(noneMatchPrefs([{ labels: ['4K'] }], [['Show.GERMAN']], p), false);
    });
});

// A language the client's table cannot resolve must not silence the whole
// list — the note would then claim nothing matches when nothing was checked.
test('an unresolvable language code is not a filter', () => {
    withPrefs({ language: 'zz' }, (p) => {
        assert.equal(p.languageName, '');
        assert.equal(matchesPrefs({ labels: ['1080p'] }, ['Show\n🇬🇧'], p), true);
    });
});

// The scene tags a release with its language only when it is not English,
// so for English an untagged title matches; any tag, a flag the table
// cannot read included, does not. Same rule as the Stremio filter.
test('english counts an untagged release', () => {
    withPrefs({ language: 'en' }, (p) => {
        assert.equal(matchesPrefs({}, ['Show.S01E01.1080p.WEB\n👤 330 💾 1.2 GB'], p), true);
        assert.equal(matchesPrefs({}, ['Show.S01E01\n🇬🇧 / 🇮🇹'], p), true);
        assert.equal(matchesPrefs({}, ['Show.S01E01\n🇷🇺'], p), false);
        assert.equal(matchesPrefs({}, ['Шоу S01E01 1080p'], p), false);
        assert.equal(matchesPrefs({}, ['Show.S01E01.iTA'], p), false);
        assert.equal(matchesPrefs({}, ['Show.S01E01\n🇸🇰'], p), false);
        assert.equal(matchesPrefs({}, ['[Group] ザ・ボーイズ 05 [1080p]'], p), false);
        // A stream that carries its release only in description, or its tag
        // only in name, is read from there -- as the server reads it.
        assert.equal(matchesPrefs({}, streamFields({ name: 'AddonX', description: 'Show.S01E01.iTA' }), p), false);
        assert.equal(matchesPrefs({}, streamFields({ name: 'AddonX\n🇸🇰', title: 'Show.S01E01' }), p), false);
        assert.equal(matchesPrefs({}, streamFields({ name: 'Torrentio\n4k', title: 'Show.S01E01.WEB' }), p), true);
        // An addon is free to send garbage: a non-string field is no text,
        // and an inherited object key is no language.
        assert.equal(matchesPrefs({}, streamFields({ title: 'Show.S01E01.WEB', description: 5 }), p), true);
        assert.equal(matchesPrefs({}, ['Show.S01E01.Constructor.1080p.WEB'], p), true);
    });
    withPrefs({ language: 'ru' }, (p) => {
        assert.equal(matchesPrefs({}, ['Show.S01E01.1080p.WEB'], p), false);
        // Each text is read on its own: a tag in description or name must
        // not switch off the Cyrillic fallback in the title.
        assert.equal(matchesPrefs({}, streamFields({ title: 'Шоу S01E01 1080p', description: 'Audio: ENG' }), p), true);
        assert.equal(matchesPrefs({}, streamFields({ title: 'Шоу S01E01 1080p', name: 'AddonX\n🇬🇧' }), p), true);
    });
});

test('noneMatchPrefs fires only when nothing in the list qualifies', () => {
    withPrefs({ resolutions: ['1080p'], language: 'ru' }, (p) => {
        const parsed = [{ labels: ['4K'] }, { labels: ['720p'] }];
        const fields = [['Show\n🇷🇺'], ['Show\n🇷🇺']];
        assert.equal(noneMatchPrefs(parsed, fields, p), true);

        // One qualifying stream is enough to keep the note away.
        parsed.push({ labels: ['1080p'] });
        fields.push(['Show\n🇷🇺']);
        assert.equal(noneMatchPrefs(parsed, fields, p), false);
    });
});

test('an empty list is not a preference miss — that is the other empty state', () => {
    withPrefs({ resolutions: ['1080p'] }, (p) => {
        assert.equal(noneMatchPrefs([], [], p), false);
    });
});
