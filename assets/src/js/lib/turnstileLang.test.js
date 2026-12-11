// The Turnstile widget's language (lib/turnstileLang.js): the page's, in
// Turnstile's code for it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync } from 'node:fs';
import { turnstileLanguage } from './turnstileLang.js';

test("every language of the site has Turnstile's code, the two regional ones with their region", () => {
    // The site's languages are its locale files: a new one without a code
    // here would quietly get the browser's language.
    const langs = readdirSync(new URL('../../../../locales/', import.meta.url))
        .filter((f) => /^[a-z]{2}\.json$/.test(f)).map((f) => f.slice(0, 2));
    assert.ok(langs.length >= 12, `locales found: ${langs}`);
    for (const l of langs) assert.notEqual(turnstileLanguage(l), 'auto', l);
    assert.equal(turnstileLanguage('zh'), 'zh-cn');
    assert.equal(turnstileLanguage('pt'), 'pt-br');
    assert.equal(turnstileLanguage('ru'), 'ru');
    assert.equal(turnstileLanguage('zh-Hans'), 'zh-cn', 'a tag with a script or region goes by its language');
});

test("a language Turnstile may not know is left to Turnstile ('auto'), never passed on", () => {
    for (const l of ['xx', '', null, 'constructor']) assert.equal(turnstileLanguage(l), 'auto', String(l));
});
