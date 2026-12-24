// "What plays next", the player's side. The server says which file follows
// this one (data-next-* on the player element, jobs/scripts/next_item.go);
// everything here is pure -- what to read, what to send, when to act -- so it
// can be tested without a player. The orchestration (DOM, history, the
// background render) lives in next-item-go.js.
//
// Why it exists: 86% of viewers who finish an episode open the next one by
// hand, and that transition costs them about a minute (list, click, a cold
// warm-up). See docs/superpowers/specs/2026-09-20-next-episode-design.md.

export function readNext(el) {
    const d = el && el.dataset;
    if (!d || !d.nextItemId || !d.nextPath) return null;
    return { itemId: d.nextItemId, path: d.nextPath, kind: d.nextKind || '', label: d.nextLabel || '' };
}

// readCarry turns the picker's CURRENT selection into the carry-* form fields
// of the next start (models.TrackCarry). Track ids are per file, so what
// travels is the intent: a language, an origin, "off". Read from the chips
// and not from a saved value: the chips are what is playing right now.
//
// Subtitles travel only when they are the viewer's CHOICE (data-saved: the
// server renders it for a choice saved earlier, markTrack moves it on every
// persisted pick). What the ladder or the audio-switch rule turned on is not
// a choice, and the next file's own ladder decides again -- which is the
// point: an episode that lacked a track in the viewer's language plays the
// English one beside a translation offer, and the next episode may well
// have one. A carry arrives on the server as a saved choice, and a saved
// choice outranks the ladder, so carrying the ladder's English pinned it
// over that episode's own Portuguese track and withdrew the offer from
// every episode after the first (review 2026-09-28). Same for a free
// viewer's phase-1 track, which used to drop the upsell from episode 2 on.
// The spec says as much: "the choice survives the transition"
// (docs/superpowers/specs/2026-09-20-next-episode-design.md).
export function readCarry(scope) {
    const out = {};
    if (!scope || typeof scope.querySelector !== 'function') return out;
    const audio = scope.querySelector('.audio[data-default="true"]');
    if (audio && audio.getAttribute('data-srclang')) {
        out['carry-audio-lang'] = audio.getAttribute('data-srclang');
        const label = audio.getAttribute('data-label');
        if (label) out['carry-audio-label'] = label;
    }
    const sub = scope.querySelector('.subtitle[data-default="true"]');
    if (sub && sub.getAttribute('data-saved') === 'true') {
        if ((sub.getAttribute('data-id') || '') === 'none') {
            out['carry-sub'] = 'off';
        } else if (sub.getAttribute('data-srclang')) {
            out['carry-sub'] = 'on';
            out['carry-sub-lang'] = sub.getAttribute('data-srclang');
            const provider = sub.getAttribute('data-provider');
            if (provider) out['carry-sub-provider'] = provider;
        }
    }
    return out;
}

// When to get the next file ready, and when to put the card up.
//
// Prewarm at 90% -- the point past which 86% go on -- but never earlier than
// PREWARM_MAX_LEAD_S before the end: the prepared render and its transcoder
// session live about ten minutes, and 10% of a long episode is more than
// that. Only while the film is actually being watched.
export const PREWARM_AT = 0.9;
export const PREWARM_AT_TRACK = 0.5;
export const PREWARM_MAX_LEAD_S = 300;
// One countdown, whatever brought the card up: ten seconds. With known credits
// it runs from the credits; without them the card comes up ten seconds before
// the end, so the number is the same 10 -> 0 and never "next in 20 s" -- the
// first version showed the card 25 s out and printed whatever was left
// (owner, 2026-09-20).
export const COUNTDOWN_S = 10;
export const CARD_LEAD_S = COUNTDOWN_S;
// After this many automatic transitions in a row with no sign of a viewer,
// ask instead of playing on: a sleeper would otherwise warm up and transcode
// a season overnight.
export const STILL_WATCHING_AFTER = 3;

// A prepared render lives about eight minutes (next-item-go.js
// PREPARED_MAX_AGE_MS): the earliest a prewarm is of any use.
export const PREWARM_EARLIEST_S = 480;
// Get the next file ready this long before the credits card can offer it.
export const PREWARM_BEFORE_CREDITS_S = 60;
// How far the clock may run past the duration and still be at the end.
const OVERRUN_S = 5;

// `creditsAt` (film time, or null) is where the credits begin as far as the
// subtitles can tell (credits.js). It only ever moves things EARLIER: the
// card from "the last ten seconds" to "when the talking stops", and the
// prewarm ahead of that card, so that "Play now" on it does not mean a minute
// of loading.
export function advancePlan({ currentTime, duration, playing, prewarmed, kind, creditsAt = null }) {
    const plan = { prewarm: false, card: false };
    if (!(duration > 0) || !(currentTime >= 0)) return plan;
    // The element's clock may run a little past the server's duration: that is
    // the end too, not a seek back. Far past it the duration is wrong, and
    // nothing is known of the end.
    const remaining = Math.max(0, duration - currentTime);
    // A song is three minutes: 10% of it is eighteen seconds, less than a cold
    // start takes, and the album would stutter between tracks. Music gets its
    // next file ready from the middle (still never more than five minutes
    // early, which is what an audiobook chapter runs into).
    const at = kind === 'track' ? PREWARM_AT_TRACK : PREWARM_AT;
    let threshold = Math.max(duration * at, duration - PREWARM_MAX_LEAD_S);
    const credits = typeof creditsAt === 'number' && creditsAt > 0 && creditsAt < duration ? creditsAt : null;
    if (credits !== null) {
        threshold = Math.min(threshold, Math.max(credits - PREWARM_BEFORE_CREDITS_S, duration - PREWARM_EARLIEST_S));
    }
    // Playing is enough; whether the tab is visible is not asked. It used to
    // be ("nobody is watching a hidden film"), and that was wrong twice over.
    // Music lives in a background tab: the first night in production 11 of 14
    // automatic moves between tracks came unprepared, ~8 s of silence between
    // songs. And a film that plays to its end in a background tab moves on
    // at `ended` all the same -- the start of the next file is not saved by
    // refusing to prepare it, only moved to the moment it hurts. The waste the
    // rule guarded against (a tab closed in the last 10%) is the same for a
    // visible tab.
    plan.prewarm = !prewarmed && playing && currentTime >= threshold && remaining > 0;
    // Music has no credits to sit through and no picture to cover: the next
    // track simply plays. The card is for video.
    const inCredits = credits !== null && currentTime >= credits;
    plan.card = kind !== 'track' && duration > 60 && currentTime - duration <= OVERRUN_S && (remaining <= CARD_LEAD_S || inCredits);
    return plan;
}

// countdown: when the automatic move happens, and how long until then -- in
// FILM time, so a pause pauses it and a seek back withdraws it with no timer
// to cancel. With known credits the move comes COUNTDOWN_S after they begin
// (owner, 2026-09-20: "a countdown with a cancel, when the credits start");
// without them it is simply the end of the file, and the number on the card is
// the time that is left.
//
// `shownAt` is the film time at which the card came up. A viewer who seeks
// INTO the credits arrives after "credits + 10 s" has already passed; counted
// from the credits alone the card read "next in 0 s" and the film left at
// once (owner, 2026-09-20). The ten seconds belong to the viewer: they start
// when the card does.
export function countdown({ currentTime, duration, creditsAt = null, shownAt = null }) {
    const credits = typeof creditsAt === 'number' && creditsAt > 0 && creditsAt < duration ? creditsAt : null;
    const from = credits !== null && typeof shownAt === 'number' ? Math.max(credits, shownAt) : credits;
    const goAt = credits !== null ? Math.min(duration, from + COUNTDOWN_S) : duration;
    return { goAt, early: credits !== null, left: Math.max(0, Math.ceil(goAt - currentTime)) };
}

// atEnd decides what `ended` -- or the end of the countdown -- means.
//
// Music has no card at all (owner, 2026-09-20): tracks follow one another the
// way an album does, or do not, by the autoplay switch. No "still listening?"
// either -- three songs is ten minutes, and an album ends by itself.
export function atEnd({ autoplay, autoStreak, cancelled, kind }) {
    if (cancelled) return 'stay';
    if (kind === 'track') return autoplay ? 'go' : 'stay';
    if (!autoplay) return 'offer';
    if (autoStreak >= STILL_WATCHING_AFTER) return 'ask';
    return 'go';
}

// From this share of a file on, it is all but finished.
export const FINISHED_AT = 0.9;

// resumeAt: an automatic transition never stops to ask "continue from 12:40?"
// -- it starts where the viewer left the next file, unless they had all but
// finished it, in which case from the top.
export function resumeAt(position, duration) {
    if (!(position > 0)) return 0;
    // An unknown duration cannot say "finished": resume, as a settings
    // restart always has (Player.wiring.test.js).
    if (!(duration > 0)) return position;
    return position / duration >= FINISHED_AT ? 0 : position;
}

const STREAK_KEY = 'wt-next-auto-streak';

export function readStreak(storage) {
    try { return Math.max(0, parseInt(storage.getItem(STREAK_KEY) || '0', 10) || 0); } catch (e) { return 0; }
}

export function writeStreak(storage, n) {
    try { storage.setItem(STREAK_KEY, String(Math.max(0, n))); } catch (e) { /* no storage */ }
}
