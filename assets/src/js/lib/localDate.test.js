import { test } from 'node:test';
import assert from 'node:assert/strict';
import { formatLocalDate, localizeDates } from './localDate.js';

const NOW = Date.parse('2026-12-20T00:00:00Z');

test('Los Angeles: the charge moment falls on the 11th', () => {
    process.env.TZ = 'America/Los_Angeles';
    assert.equal(formatLocalDate('2027-01-12T00:00:00Z', 'ru', false, NOW), '11 января');
    assert.equal(formatLocalDate('2027-01-12T00:00:00Z', 'ru', true, NOW), '11 января в 16:00');
});

test('Moscow: the 12th', () => {
    process.env.TZ = 'Europe/Moscow';
    assert.equal(formatLocalDate('2027-01-12T00:00:00Z', 'ru', false, NOW), '12 января');
});

test('year only beyond 182 days', () => {
    process.env.TZ = 'Europe/Moscow';
    const at = Date.parse('2027-01-12T00:00:00Z');
    assert.doesNotMatch(formatLocalDate('2027-01-12T00:00:00Z', 'ru', false, at - 182 * 864e5), /2027/);
    assert.match(formatLocalDate('2027-01-12T00:00:00Z', 'ru', false, at - 182 * 864e5 - 36e5), /2027/);
});

test('garbage stays unformatted', () => {
    assert.equal(formatLocalDate('not a date', 'ru', false, NOW), null);
});

test('localizeDates rewrites only valid <time>', (t) => {
    // The clock and the zone are pinned here: the year rule reads Date.now(),
    // and this test must not depend on the calendar or on the test before it.
    process.env.TZ = 'Europe/Moscow';
    t.mock.method(Date, 'now', () => NOW);
    globalThis.document = { documentElement: { lang: 'ru' } };
    t.after(() => { delete globalThis.document; });

    const time = (datetime, kind, text) => ({
        dataset: { localizeDate: kind },
        getAttribute: name => (name === 'datetime' ? datetime : null),
        textContent: text,
    });
    const date = time('2027-01-12T00:00:00Z', 'date', '2027-01-12');
    const datetime = time('2027-01-12T00:00:00Z', 'datetime', '2027-01-12 00:00 UTC');
    const broken = time('x', 'date', '2027-01-12');
    const root = {
        querySelectorAll(selector) {
            assert.equal(selector, 'time[data-localize-date]');
            return [date, datetime, broken];
        },
    };

    localizeDates(root);

    assert.equal(date.textContent, '12 января');
    assert.equal(datetime.textContent, '12 января в 3:00');
    assert.equal(broken.textContent, '2027-01-12');
});
