import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { readNext, readCarry, advancePlan, atEnd, resumeAt, readStreak, writeStreak, countdown, STILL_WATCHING_AFTER } from './next-item.js';

const dom = (html) => new JSDOM(`<!doctype html><body>${html}</body>`).window.document;

test('readNext: both the id and the path, or nothing', () => {
    const d = dom('<video id="a" data-next-item-id="i2" data-next-path="S01/e02.mkv" data-next-kind="episode" data-next-label="S01E02 · Two"></video><video id="b" data-next-item-id="i2"></video><video id="c"></video>');
    assert.deepEqual(readNext(d.getElementById('a')), { itemId: 'i2', path: 'S01/e02.mkv', kind: 'episode', label: 'S01E02 · Two' });
    assert.equal(readNext(d.getElementById('b')), null, 'half a description starts nothing');
    assert.equal(readNext(d.getElementById('c')), null);
    assert.equal(readNext(null), null);
});

test('readCarry reads what is playing now, as intent', () => {
    const d = dom(`
        <button class="audio" data-id="mp-0" data-srclang="ru" data-label="Dub"></button>
        <button class="audio" data-default="true" data-id="mp-1" data-srclang="en" data-label="Original (5.1)"></button>
        <button class="subtitle" data-id="none"></button>
        <button class="subtitle" data-default="true" data-saved="true" data-id="os-7" data-srclang="ru" data-provider="OpenSubtitles"></button>`);
    assert.deepEqual(readCarry(d), {
        'carry-audio-lang': 'en', 'carry-audio-label': 'Original (5.1)',
        'carry-sub': 'on', 'carry-sub-lang': 'ru', 'carry-sub-provider': 'OpenSubtitles',
    });
});

test('readCarry: subtitles off is an intent too; a track with no language is not', () => {
    const off = dom('<button class="subtitle" data-default="true" data-saved="true" data-id="none" data-srclang=""></button>');
    assert.deepEqual(readCarry(off), { 'carry-sub': 'off' });
    const und = dom('<button class="audio" data-default="true" data-id="mp-0" data-srclang=""></button><button class="subtitle" data-default="true" data-saved="true" data-id="u1" data-srclang=""></button>');
    assert.deepEqual(readCarry(und), {}, 'nothing to match in the next file');
    assert.deepEqual(readCarry(null), {});
});

// Only a choice travels (review 2026-09-28). The ladder's English track
// beside a translation offer is not one: carried, it arrived on the next
// episode as a saved choice, beat that episode's own Portuguese track and
// withdrew the offer. The next file's ladder decides instead -- and
// "off" the ladder reached (audio already in the viewer's language) is
// likewise not the viewer's "off". The audio carry is not affected.
//
// Negative control: without the data-saved test in readCarry both halves
// carry a subtitle intent.
test('readCarry: what the ladder turned on is not a choice and does not travel', () => {
    const ladder = dom(`
        <button class="audio" data-default="true" data-id="mp-1" data-srclang="en" data-label="Original"></button>
        <button class="subtitle" data-id="none"></button>
        <button class="subtitle" data-default="true" data-id="os-1" data-srclang="en" data-provider="OpenSubtitles"></button>
        <button class="subtitle" data-offered="true" data-id="tr-pt" data-srclang="pt" data-provider="Translated"></button>`);
    assert.deepEqual(readCarry(ladder), { 'carry-audio-lang': 'en', 'carry-audio-label': 'Original' });
    const ladderOff = dom('<button class="subtitle" data-default="true" data-id="none" data-srclang=""></button>');
    assert.deepEqual(readCarry(ladderOff), {});
    // A saved mark on a chip that is no longer playing is some other
    // state (a deleted upload landing on None): still not carried.
    const stale = dom('<button class="subtitle" data-default="true" data-id="none"></button><button class="subtitle" data-saved="true" data-id="u1" data-srclang="pt" data-provider="UserSubtitle"></button>');
    assert.deepEqual(readCarry(stale), {});
});

test('prewarm at 90%, but not more than five minutes early, and only while playing', () => {
    const base = { duration: 1200, playing: true, prewarmed: false, kind: 'episode' };
    assert.equal(advancePlan({ ...base, currentTime: 1000 }).prewarm, false, '83%');
    assert.equal(advancePlan({ ...base, currentTime: 1085 }).prewarm, true, '90%');
    assert.equal(advancePlan({ ...base, currentTime: 1085, playing: false }).prewarm, false, 'paused');
    assert.equal(advancePlan({ ...base, currentTime: 1085, prewarmed: true }).prewarm, false, 'once');
    // A two-hour file: 90% is twelve minutes before the end -- longer than a
    // prepared render lives. Five minutes it is.
    const long = { ...base, duration: 7200 };
    assert.equal(advancePlan({ ...long, currentTime: 6600 }).prewarm, false, '91%, but ten minutes to go');
    assert.equal(advancePlan({ ...long, currentTime: 6905 }).prewarm, true);
    assert.equal(advancePlan({ ...base, duration: 0, currentTime: 5 }).prewarm, false, 'unknown duration');
});

test('the card is for video, in the last ten seconds when the credits are unknown', () => {
    const base = { duration: 1200, playing: true, prewarmed: true, kind: 'episode' };
    assert.equal(advancePlan({ ...base, currentTime: 1180 }).card, false, 'twenty seconds out: not yet');
    assert.equal(advancePlan({ ...base, currentTime: 1191 }).card, true);
    assert.equal(advancePlan({ ...base, currentTime: 1191, kind: 'track' }).card, false, 'music just plays on');
    assert.equal(advancePlan({ ...base, duration: 40, currentTime: 35 }).card, false, 'a clip is not an episode');
    // ...so the number on it is the same ten, never "next in 20 s".
    assert.equal(countdown({ currentTime: 1190, duration: 1200 }).left, 10);
});

// The element's clock runs a little past the server's duration: the card went
// at the first frame past it, and came up again at `ended`.
test('a clock past the duration is the end, not a seek back', () => {
    const base = { duration: 1200, currentTime: 1200.4, playing: true, prewarmed: false, kind: 'episode' };
    assert.equal(advancePlan(base).card, true);
    assert.equal(advancePlan({ ...base, creditsAt: 1000 }).card, true);
    assert.equal(advancePlan(base).prewarm, false, 'nothing left to get ready for');
    assert.equal(advancePlan({ ...base, kind: 'track' }).card, false);
    // Far past it the duration is wrong: a card would stay up to the real end.
    assert.equal(advancePlan({ ...base, currentTime: 1300 }).card, false);
    assert.equal(advancePlan({ ...base, currentTime: 1300, creditsAt: 1000 }).card, false);
});

test('what `ended` means', () => {
    assert.equal(atEnd({ autoplay: true, autoStreak: 0, cancelled: false }), 'go');
    assert.equal(atEnd({ autoplay: true, autoStreak: 0, cancelled: true }), 'stay');
    assert.equal(atEnd({ autoplay: false, autoStreak: 0, cancelled: false }), 'offer');
    assert.equal(atEnd({ autoplay: true, autoStreak: STILL_WATCHING_AFTER, cancelled: false }), 'ask', 'a sleeper does not transcode a season');
    // Music: no card in any state -- it plays on or it does not.
    assert.equal(atEnd({ autoplay: true, autoStreak: 99, cancelled: false, kind: 'track' }), 'go', 'an album is more than three tracks');
    assert.equal(atEnd({ autoplay: false, autoStreak: 0, cancelled: false, kind: 'track' }), 'stay');
});

test('an automatic transition resumes quietly, or from the top if it was finished', () => {
    assert.equal(resumeAt(600, 2400), 600);
    assert.equal(resumeAt(2300, 2400), 0);
    assert.equal(resumeAt(0, 2400), 0);
    assert.equal(resumeAt(600, 0), 600, 'an unknown duration cannot say finished');
});

test('the streak survives a transition and a storage that throws', () => {
    const m = new Map();
    const s = { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, v) };
    assert.equal(readStreak(s), 0);
    writeStreak(s, 2);
    assert.equal(readStreak(s), 2);
    m.set('wt-next-auto-streak', 'junk');
    assert.equal(readStreak(s), 0);
    const bad = { getItem() { throw new Error('x'); }, setItem() { throw new Error('x'); } };
    assert.equal(readStreak(bad), 0);
    writeStreak(bad, 1);
});

test('known credits move the card and the prewarm earlier, never later', () => {
    const base = { duration: 2700, playing: true, prewarmed: false, kind: 'episode' };
    // Credits at 2400 (five minutes of them). Without the hint: prewarm at
    // 2430 (90% = 2430, d-300 = 2400 -> max), card at 2675.
    assert.equal(advancePlan({ ...base, currentTime: 2350 }).prewarm, false);
    assert.equal(advancePlan({ ...base, currentTime: 2350, creditsAt: 2400 }).prewarm, true, 'a minute before the card can offer it');
    assert.equal(advancePlan({ ...base, currentTime: 2330, creditsAt: 2400 }).prewarm, false);
    assert.equal(advancePlan({ ...base, currentTime: 2410, prewarmed: true }).card, false);
    assert.equal(advancePlan({ ...base, currentTime: 2410, prewarmed: true, creditsAt: 2400 }).card, true, 'the talking has stopped');
    assert.equal(advancePlan({ ...base, currentTime: 2390, prewarmed: true, creditsAt: 2400 }).card, false);
    // Never earlier than a prepared render can live.
    assert.equal(advancePlan({ ...base, currentTime: 2150, creditsAt: 2160 }).prewarm, false, 'eight minutes is the floor');
    assert.equal(advancePlan({ ...base, currentTime: 2225, creditsAt: 2160 }).prewarm, true);
    // A hint that makes no sense is no hint.
    assert.equal(advancePlan({ ...base, currentTime: 2000, prewarmed: true, creditsAt: 9999 }).card, false);
    assert.equal(advancePlan({ ...base, currentTime: 2000, prewarmed: true, creditsAt: 0 }).card, false);
    // The end-of-file rule still stands on its own.
    assert.equal(advancePlan({ ...base, currentTime: 2692, prewarmed: true, creditsAt: null }).card, true);
    // Music has no credits card.
    assert.equal(advancePlan({ ...base, currentTime: 2410, kind: 'track', creditsAt: 2400 }).card, false);
});

test('the countdown runs in film time: ten seconds into the credits, or to the end', () => {
    assert.deepEqual(countdown({ currentTime: 2400, duration: 2700, creditsAt: 2400 }), { goAt: 2410, early: true, left: 10 });
    assert.equal(countdown({ currentTime: 2406.2, duration: 2700, creditsAt: 2400 }).left, 4);
    assert.equal(countdown({ currentTime: 2415, duration: 2700, creditsAt: 2400 }).left, 0, 'time to go');
    // No credits known: the number is simply what is left of the file.
    assert.deepEqual(countdown({ currentTime: 2692, duration: 2700 }), { goAt: 2700, early: false, left: 8 });
    // Credits in the last seconds never push the move past the end.
    assert.equal(countdown({ currentTime: 2695, duration: 2700, creditsAt: 2696 }).goAt, 2700);
    assert.equal(countdown({ currentTime: 100, duration: 2700, creditsAt: 9999 }).early, false, 'a hint that makes no sense is no hint');
});

test('a viewer who seeks into the credits still gets their ten seconds', () => {
    // Credits at 2400; the viewer lands at 2500 and the card comes up there.
    const cd = countdown({ currentTime: 2500, duration: 2700, creditsAt: 2400, shownAt: 2500 });
    assert.equal(cd.left, 10, 'not "next in 0 s"');
    assert.equal(cd.goAt, 2510);
    // Arriving with the credits, as usual: unchanged.
    assert.equal(countdown({ currentTime: 2400, duration: 2700, creditsAt: 2400, shownAt: 2400 }).goAt, 2410);
    // Seven seconds from the end there are only seven to give.
    assert.equal(countdown({ currentTime: 2693, duration: 2700, creditsAt: 2400, shownAt: 2693 }).left, 7);
});

test('music gets its next track ready from the middle, not from the last seconds', () => {
    const song = { duration: 180, playing: true, prewarmed: false, kind: 'track' };
    assert.equal(advancePlan({ ...song, currentTime: 80 }).prewarm, false);
    assert.equal(advancePlan({ ...song, currentTime: 95 }).prewarm, true, 'half way: eighty-five seconds for a cold start');
    assert.equal(advancePlan({ ...song, currentTime: 95, kind: 'episode' }).prewarm, false, 'an episode still waits for 90%');
    // An audiobook chapter: five minutes before the end, not thirty.
    const chapter = { ...song, duration: 3600 };
    assert.equal(advancePlan({ ...chapter, currentTime: 1900 }).prewarm, false);
    assert.equal(advancePlan({ ...chapter, currentTime: 3305 }).prewarm, true);
});

test('the plan does not ask whether the tab is visible', () => {
    // It used to, and music -- which lives in a background tab -- went
    // unprepared; so did a film left playing to its end in one. The caller
    // feeds this from `timeupdate`, which a background tab still fires.
    const film = { duration: 2000, currentTime: 1900, playing: true, prewarmed: false, kind: 'episode' };
    assert.equal(advancePlan({ ...film, hidden: true }).prewarm, true);
    assert.equal(advancePlan({ ...film, playing: false, hidden: true }).prewarm, false, 'paused is still paused');
    const song = { duration: 200, currentTime: 120, playing: true, prewarmed: false, kind: 'track' };
    assert.equal(advancePlan({ ...song, hidden: true }).prewarm, true);
});
