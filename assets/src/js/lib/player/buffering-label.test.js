import test from 'node:test';
import assert from 'node:assert/strict';
import { cssRules, findRule, color, over, contrast, hex } from '../../test/css.mjs';
import { answerLabel, capLock, lockKey, statusSpoke } from './buffering-label.js';

// The label the transfer status publishes while the viewer is held at the
// cap (lib/transferStatus.js playerLabel), in the shape the lock needs.
const LABEL = {
    rate: '5 Мбит/с',
    title: 'Видео подгружается медленнее, чем играет',
    sub: 'Без подписки — до 5 Мбит/с',
    cta: { label: 'Смотреть без ограничения скорости', note: '', url: '/ru/trial?from=player-label' },
    props: {},
};
// A wait on screen, past any grace window.
const WAIT = { label: LABEL, graceSec: 600, movieTime: 700 };

test('a wait with the status\'s word on the cap: the lock', () => {
    assert.equal(capLock(WAIT), LABEL);
    assert.equal(capLock({ ...WAIT, graceSec: 0, movieTime: 5 }), LABEL, 'no grace window at all');
    assert.equal(capLock({ ...WAIT, movieTime: 600 }), LABEL, 'the window is over at its end');
});

test('no word on the cap, or not a whole one: the plain pill', () => {
    assert.equal(capLock({ ...WAIT, label: null }), null, 'the swarm, the network, an embed');
    assert.equal(capLock({ ...WAIT, label: { ...LABEL, rate: '' } }), null, 'no rate to say');
    assert.equal(capLock({ ...WAIT, label: { ...LABEL, cta: null } }), null, 'no card to open');
    assert.equal(capLock({ ...WAIT, label: { ...LABEL, cta: { ...LABEL.cta, url: '' } } }), null, 'no link on the card');
    assert.equal(capLock(), null);
});

test('inside the free grace window by movie time: the plain pill, whatever the word', () => {
    assert.equal(capLock({ ...WAIT, movieTime: 30 }), null);
    assert.equal(capLock({ ...WAIT, movieTime: 599.9 }), null, 'a session seek back into the window');
});

test('the grace popup up, or coming up this render: the plain pill', () => {
    assert.equal(capLock({ ...WAIT, graceUp: true }), null);
});

// ---- the lock by the viewer's answer to the grace popup (owner, 2026-09-27) ---
//
// "After a seek the 20-minute popup appeared; after I answered that I want
// slow, a plain Buffering hung with no lock." The answer says the rest of the
// film is at the cap before the status can: the player draws the lock at
// once, with the card the stream job rendered on its element.

// The element as stream_video.html renders it for a free viewer with a grace
// window and the promo plan's trial on sale (the Go render test proves these
// are the status box's own words: services/template/cap_card_render_test.go).
const JOB = {
    capCardRate: '5\u00a0Мбит/с',
    capCardSub: 'Без подписки — до 5\u00a0Мбит/с',
    capCardTitle: 'Видео подгружается медленнее, чем играет',
    capCardCta: 'Смотреть без ограничения скорости',
    capCardUrl: '/ru/trial?from=player-label',
    capCardTarget: 'trial',
    capCardNote: '7 дней бесплатно · отмена в любой момент',
    capCardAuth: 'anon',
    capCardTier: 'free',
};
const el = (dataset) => ({ dataset: { ...dataset } });
const ANSWER = answerLabel(el(JOB));
const ANSWERED = { ...WAIT, label: null, answer: ANSWER, answered: true };

test('the stream job\'s card: the status label\'s shape, its line the element\'s own', () => {
    assert.deepEqual(ANSWER, {
        rate: JOB.capCardRate,
        title: JOB.capCardTitle,
        sub: JOB.capCardSub,
        cta: { label: JOB.capCardCta, note: JOB.capCardNote, url: JOB.capCardUrl },
        props: { ctx: 'stream', location: 'player', auth: 'anon', state: 'stream_stall', tier: 'free', target: 'trial', source: 'grace-answer' },
    });
    const needs = 'Без подписки — до 5 Мбит/с, а файлу нужно 8,7 Мбит/с';
    assert.equal(answerLabel(el({ ...JOB, statusStallSub: needs })).sub, needs, 'what the file needs, as the status\'s label takes it');
    assert.equal(answerLabel(el({ ...JOB, capCardNote: undefined })).cta.note, '', 'a checkout: no trial note');
    assert.equal(answerLabel(el({ ...JOB, capCardUrl: 'https://pay.example/silver' })).cta.url, 'https://pay.example/silver');
});

test('no card, or not a whole one: none', () => {
    assert.equal(answerLabel(el({})), null, 'no grace window, an embed, nothing on sale: the job rendered none');
    for (const k of ['capCardRate', 'capCardTitle', 'capCardCta', 'capCardUrl']) {
        assert.equal(answerLabel(el({ ...JOB, [k]: '' })), null, `no ${k}`);
    }
    for (const url of ['javascript:alert(1)', '//evil.example/x', 'http://pay.example/silver', 'data:text/html,x']) {
        assert.equal(answerLabel(el({ ...JOB, capCardUrl: url })), null, `not our link: ${url}`);
    }
    assert.equal(answerLabel(null), null);
});

test('answered: the lock at once with the job\'s card, before the status has a word', () => {
    assert.equal(capLock(ANSWERED), ANSWER);
    assert.equal(capLock({ ...ANSWERED, answered: false }), null, 'not answered: the status\'s word or nothing');
    assert.equal(capLock({ ...ANSWERED, answer: null }), null, 'no card rendered (nothing faster on sale): the plain pill');
    assert.equal(capLock({ ...ANSWERED, answer: { ...ANSWER, cta: { ...ANSWER.cta, url: '' } } }), null, 'not a whole card');
});

test('the status\'s word, when there is one, is the lock: one source of truth', () => {
    assert.equal(capLock({ ...ANSWERED, label: LABEL }), LABEL);
    assert.equal(capLock({ ...ANSWERED, label: { ...LABEL, rate: '' } }), ANSWER, 'not a whole word: the answer\'s');
});

test('answered, but the file fits under the cap: the plain pill until the status says otherwise', () => {
    assert.equal(capLock({ ...ANSWERED, fitsCap: true }), null);
    assert.equal(capLock({ ...ANSWERED, fitsCap: true, label: LABEL }), LABEL, 'the status\'s rules for a fitting file stand');
});

test('answered, back inside the grace window or the popup up: the plain pill', () => {
    assert.equal(capLock({ ...ANSWERED, movieTime: 599 }), null, 'a seek back before the window\'s end plays at the grace rate');
    assert.equal(capLock({ ...ANSWERED, graceUp: true }), null);
});

// The answer covers the gap before the status's word, not a word that says
// no: a swarm-bound torrent (a few seeders slower than the cap), no seeders,
// pieces nobody has, nothing flowing -- a trial would not end those waits,
// and statusview refuses to sell there on purpose.
test('answered, but the status names another cause for the wait: the plain pill', () => {
    for (const cause of ['swarm', 'noseed', 'missing', 'missing_idle', 'vault_missing', 'stalled', 'checking']) {
        assert.equal(capLock({ ...ANSWERED, cause }), null, cause);
    }
    assert.equal(capLock({ ...ANSWERED, cause: '' }), ANSWER, 'no cause named: the gap before the verdict, the answer\'s');
});

test('answered, the status has spoken on this stretch: its word alone', () => {
    assert.equal(capLock({ ...ANSWERED, spoke: true }), null, 'its label taken back: plain, not the answer\'s lock again');
    assert.equal(capLock({ ...ANSWERED, spoke: true, label: LABEL }), LABEL, 'its label: the lock');
});

test('statusSpoke: the status\'s label since the answer on this stretch past the window', () => {
    const past = { answered: true, graceSec: 600, movieTime: 700 };
    assert.equal(statusSpoke(false, { ...past, label: null }), false, 'no label yet: the gap');
    assert.equal(statusSpoke(false, { ...past, label: LABEL }), true, 'its label up');
    assert.equal(statusSpoke(true, { ...past, label: null }), true, 'taken back: still its word');
    assert.equal(statusSpoke(false, { ...past, label: { ...LABEL, cta: null } }), false, 'not a whole label: no word');
    assert.equal(statusSpoke(false, { ...past, answered: false, label: LABEL }), false, 'not answered: nothing to end');
    assert.equal(statusSpoke(true, { ...past, movieTime: 599, label: null }), false, 'back inside the window: a new stretch');
    assert.equal(statusSpoke(false, { ...past, movieTime: 599, label: LABEL }), false, 'inside the window its label is not the stretch\'s');
    assert.equal(statusSpoke(true, { ...past, graceSec: 0, movieTime: 5 }), true, 'no window at all: nothing resets it');
});

test('one lock seen is one lock seen, whichever of the two raised it', () => {
    const status = { ...LABEL, props: { ...ANSWER.props, source: 'status' } };
    assert.equal(lockKey(status), lockKey(ANSWER));
    assert.notEqual(lockKey({ ...status, props: { ...status.props, tier: 'bronze' } }), lockKey(ANSWER), 'other props: another lock');
    assert.equal(lockKey({ props: { b: 1, a: 2 } }), lockKey({ props: { a: 2, b: 1 } }), 'whatever the order');
    assert.equal(lockKey(null), lockKey({}));
});

// ---- the pill's colours (player.css) ---------------------------------------
//
// Owner, 2026-09-26: on a white frame the lock's pink hover fill turned the
// pill into a light-pink blob, its white "Buffering" gone. The pill is dark
// in every state; hovered or open it only lightens a little. Read from the
// stylesheet itself, and the contrast computed over a pure white frame --
// the worst frame there is for white text on a translucent pill.

const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));
// Every rule whose selector names the pill, those inside @media included.
const pillRules = rules.filter((r) => r.sel.includes('wt-buffering-pill')).map((r) => [r.sel, r.decls]);
// The rule whose selector list has exactly `sel`, at the top level.
const rule = (sel) => {
    const d = findRule(rules, sel);
    assert.ok(d, `a rule for ${sel}`);
    return d;
};

// The layers of a background, bottom first: the colour, and every flat
// gradient over it (one colour at every stop) as a layer of that colour.
const layers = (bg) => {
    // Split at the commas outside parentheses.
    const parts = [];
    let depth = 0;
    let cur = '';
    for (const ch of bg) {
        if (ch === '(') depth++;
        if (ch === ')') depth--;
        if (ch === ',' && depth === 0) {
            parts.push(cur.trim());
            cur = '';
        } else {
            cur += ch;
        }
    }
    parts.push(cur.trim());
    return parts.map((part) => {
        const stops = part.match(/rgba?\([^)]*\)/g) || [];
        assert.ok(stops.length && stops.every((x) => x.replace(/\s/g, '') === stops[0].replace(/\s/g, '')), `a flat layer: ${part}`);
        return color(stops[0]);
    }).reverse();
};
// The layers painted over the frame, bottom first.
const paint = (frame, ls) => ls.reduce((under, { rgb, a }) => over(under, rgb, a), frame);
const WHITE = [255, 255, 255];
const PINKS = /232,\s*67,\s*147|253,\s*121,\s*168|#fd79a8|#e84393/i;

test('the pill is dark in every state: no pink fill anywhere on it', () => {
    for (const [sel, decls] of pillRules) {
        for (const prop of ['background', 'background-color', 'background-image']) {
            if (decls[prop]) assert.doesNotMatch(decls[prop], PINKS, `${sel} ${prop}`);
        }
    }
    const hover = rule('button.wt-buffering-pill:hover');
    assert.deepEqual(rule('button.wt-buffering-pill[aria-expanded="true"]'), hover, 'open looks as hovered');
    const base = layers(rule('.wt-buffering-pill').background);
    const lit = layers(hover.background);
    assert.deepEqual(lit[0], base[0], 'hovered: the same dark base under it');
    assert.ok(lit.slice(1).every(({ rgb }) => rgb.every((c) => c === 255)), 'and only white over it: lighter, not another colour');
    assert.ok(lit.slice(1).reduce((s, { a }) => s + a, 0) <= 0.12, 'a little lighter');
});

test('on a pure white frame the words and the cap read at 4.5:1 or better, hovered too', () => {
    const text = hex(rule('.wt-buffering-pill').color);
    const pink = hex(rule('.wt-buffering-cap').color);
    for (const [state, sel] of [['at rest', '.wt-buffering-pill'], ['hovered or open', 'button.wt-buffering-pill:hover']]) {
        const bg = paint(WHITE, layers(rule(sel).background));
        assert.ok(contrast(text, bg) >= 4.5, `${state}: "Buffering" ${contrast(text, bg).toFixed(2)}:1`);
        assert.ok(contrast(pink, bg) >= 4.5, `${state}: the cap ${contrast(pink, bg).toFixed(2)}:1`);
    }
});

// Owner, 2026-12-12: an icon of 16 px or less is drawn with a 2 px line at
// the size it is drawn at (at 1.25-1.75 px the chevron and the spinner
// blurred at 1x). Every stroked icon of the pill and its cards, and of the
// player's own pills (Player.jsx: the upsell's lock, the offer's ×, "caught
// up"), at every size player.css and style.css give it: stroke-width of the
// 24 viewBox x px / 24. A stroked icon in either file that is not listed
// here is an error: its size is not known to be checked.
const style = cssRules(new URL('../../../styles/style.css', import.meta.url));
const FINE = '@media (pointer: fine)';
const sizeOf = (sheet, sel, at = []) => {
    const d = findRule(sheet, sel, at);
    assert.ok(d && d.width, `a width for ${sel}`);
    return parseFloat(d.width);
};
const PILL = () => sizeOf(rules, '.wt-catchup svg');
const ICONS = [
    ['BufferingLabel.jsx', 'Spinner', [sizeOf(rules, '.wt-buffering-spin'), sizeOf(rules, '.wt-player--fullscreen .wt-buffering-spin', [FINE])]],
    ['BufferingLabel.jsx', 'ChevronIcon', [sizeOf(rules, '.wt-buffering-chev'), sizeOf(rules, '.wt-player--fullscreen .wt-buffering-chev', [FINE])]],
    ['BufferingLabel.jsx', 'LockIcon', [sizeOf(rules, '.wt-buffering-cap svg'), sizeOf(rules, '.wt-player--fullscreen .wt-buffering-cap svg', [FINE]), PILL()]],
    ['BufferingLabel.jsx', 'CloseIcon', [sizeOf(rules, '.wt-cap-card-x svg')]],
    ['BufferingLabel.jsx', 'ClockIcon', [sizeOf(style, '.tx-bolt')]],
    ['BufferingLabel.jsx', 'AlertIcon', [sizeOf(style, '.tx-bolt')]],
    ['Player.jsx', 'CheckIcon', [PILL()]],
    ['Player.jsx', 'OfferCloseIcon', [sizeOf(rules, '.wt-offer .wt-catchup-close svg')]],
];
test('every stroked icon of the pills and their cards is drawn with a 2 px line', async () => {
    const { readFile } = await import('node:fs/promises');
    for (const file of new Set(ICONS.map(([f]) => f))) {
        const src = await readFile(new URL(`./${file}`, import.meta.url), 'utf8');
        const bodies = [];
        for (const [, name, sizes] of ICONS.filter(([f]) => f === file)) {
            const body = src.match(new RegExp(`function ${name}\\([^)]*\\) \\{[\\s\\S]*?<\\/svg>`));
            assert.ok(body, `${name} in ${file}`);
            bodies.push([body.index, body.index + body[0].length]);
            assert.match(body[0], /viewBox="0 0 24 24"/, name);
            const widths = [...body[0].matchAll(/stroke-width="([\d.]+)"/g)].map((m) => Number(m[1]));
            assert.ok(widths.length, `${name} is stroked`);
            for (const px of sizes) {
                for (const w of widths) assert.ok(w * px / 24 >= 2, `${name}: ${w} of 24 at ${px} px is ${(w * px / 24).toFixed(2)} px`);
            }
        }
        for (const m of src.matchAll(/<svg[\s\S]*?<\/svg>/g)) {
            if (!m[0].includes('stroke-width')) continue;
            assert.ok(bodies.some(([a, b]) => m.index >= a && m.index < b), `${file}: a stroked icon outside the listed ones: ${m[0].slice(0, 120)}`);
        }
    }
});

// The slow pill in every language is wider than a 320 px phone's player
// (ru 308 px on touch in 286): in a narrow player it says the slow start
// without "Buffering" -- the spinner says that. The overlay is the
// container; the lock keeps its word.
test('a narrow player: the slow pill without its "Buffering"', () => {
    assert.equal(rule('.wt-buffering')['container-type'], 'inline-size');
    const narrow = rules.filter((r) => r.at.length === 1 && /^@container \(max-width: \d+px\)$/.test(r.at[0]) && r.sel.includes('wt-buffering-pill--slow'));
    assert.equal(narrow.length, 1);
    const sels = narrow[0].sel.split(',').map((x) => x.trim());
    assert.deepEqual(sels, ['.wt-buffering-pill--slow .wt-buffering-word', '.wt-buffering-pill--slow .wt-buffering-sep']);
    assert.equal(narrow[0].decls.display, 'none');
    const px = Number(narrow[0].at[0].match(/(\d+)px/)[1]);
    assert.ok(px >= 308 && px < 326, `at least the widest pill (ru, 308 px), below a 360 px phone's 326: ${px}`);
});

// "Couldn't start" (owner, 2026-12-12): the site's error tone, the edge and
// the words of .tx-node[data-tone=err]; read at 4.5:1 or better on a pure
// white frame at rest, hovered and open -- the white layer the other pills
// take on hover put #f87171 at 4.3:1. Hovered or open it takes a layer of
// its own tone instead: with the edge alone it hardly changed beside the
// lock and the slow pill (review, 2026-12-12), so its fill steps at least
// 1.1:1 on black and on white (theirs 1.20 and 1.28).
test('the failed pill: the error tone, 4.5:1 or better on a white frame in every state, its own tone lit on hover', () => {
    const err = findRule(style, '.tx-node[data-tone="err"] .tx-pill');
    const failed = rule('button.wt-buffering-pill--failed');
    assert.equal(failed.color, err.color);
    assert.equal(failed['border-color'], err['border-color']);
    const base = layers(failed.background);
    for (const sel of ['button.wt-buffering-pill--failed:hover', 'button.wt-buffering-pill--failed[aria-expanded="true"]']) {
        const d = rules.filter((r) => r.at.length === 0 && r.sel.split(',').map((x) => x.trim()).includes(sel));
        assert.ok(d.length, sel);
        const lit = layers(d.map((r) => r.decls.background).filter(Boolean).pop());
        const painted = paint(WHITE, lit);
        assert.ok(contrast(hex(failed.color), painted) >= 4.5, `${sel}: ${contrast(hex(failed.color), painted).toFixed(2)}:1`);
        assert.deepEqual(lit[0], base[0], `${sel}: the same dark base`);
        assert.ok(lit.length > 1 && lit.slice(1).every(({ rgb }) => rgb.join() === hex(err.color).join()), `${sel}: lit by the error tone alone`);
        for (const [name, frame] of [['black', [0, 0, 0]], ['white', WHITE]]) {
            const step = contrast(paint(frame, lit), paint(frame, base));
            assert.ok(step >= 1.1, `${sel} on ${name}: the fill steps ${step.toFixed(3)}:1`);
        }
    }
    const rest = paint(WHITE, base);
    assert.ok(contrast(hex(failed.color), rest) >= 4.5, `at rest ${contrast(hex(failed.color), rest).toFixed(2)}:1`);
});

// A start that never got its playlist dies in the 150 px box a video has
// before its metadata, and the 44 px touch pill lay on the seek strip
// (review, 2026-12-12): a slow or failed start holds the box at the demo
// card's 190 px, the lock winning its pill too (the overlay's mark, not the
// pill's kind). Not the lock alone -- it comes and goes while a 170 px box plays.
test('a slow or failed start holds the box at 190 px, the lock alone does not', () => {
    assert.equal((findRule(rules, '.wt-player--video:has(.wt-buffering--slow)') || {})['min-height'], '190px');
    const floors = rules.filter((r) => r.decls['min-height'] && r.sel.includes('wt-player--video'));
    assert.ok(!floors.some((r) => /wt-buffering--button|wt-buffering-pill--cap|wt-buffering-pill\)|wt-buffering\)/.test(r.sel)), 'no floor for the lock');
});

test('the lock shows the keyboard\'s focus', () => {
    const ring = rule('button.wt-buffering-pill:focus-visible');
    assert.match(ring.outline, /^2px solid /);
    assert.ok(ring['box-shadow'], 'on a dark halo, seen on a white frame too');
});
