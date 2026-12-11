// Shared text-clamping math for the inline "…" expanders — the Preact
// ExpandableText (Discover modal, AI recs) and the vanilla plot clamp in
// app/resource/get.js use the same cut search so the two can't drift.

// Line-height factor the height budget is computed with. Must match the
// leading-* utility on the clamped text: every call site uses
// leading-relaxed (1.625). The resource-page template hardcodes the
// product (max-h-[4.875em] = 3 × 1.625) in
// templates/views/resource/get.html — keep them in sync.
export const CLAMP_LINE_HEIGHT = 1.625;

// findTextCut returns the longest prefix of `text` that fits the
// element's height budget with room reserved for the inline "…" link
// (three ellipsis chars approximate its rendered width), or null when
// the full text already fits. `meas` must have max-height + overflow
// hidden applied; its textContent is mutated during the binary search —
// callers re-render or discard the element afterwards.
export function findTextCut(meas, text) {
    meas.textContent = text;
    const limit = meas.clientHeight;
    if (meas.scrollHeight <= limit + 1) return null;
    let lo = 0, hi = text.length;
    while (lo < hi) {
        const mid = Math.ceil((lo + hi) / 2);
        meas.textContent = text.slice(0, mid) + '………';
        if (meas.scrollHeight <= limit + 1) lo = mid;
        else hi = mid - 1;
    }
    return lo;
}

// How far trimTextCut backs off a cut that fell inside a word: a word
// longer than this (an address, a run of text without spaces) is cut where
// it is rather than dropped whole.
export const CUT_BACKOFF = 20;

// trimTextCut slices at the cut point and drops trailing whitespace /
// punctuation so the inline "…" doesn't trail a comma or period. A cut inside
// a word goes back to the space before it when that is near ("В м …" was the
// plot's last line, 2026-12-11 audit). Han text has no spaces and every
// character is a word: a cut there or next to it stays.
export function trimTextCut(text, cut) {
    let s = text.slice(0, cut);
    const word = /[^\s\p{sc=Han}]/u;
    if (word.test(text.charAt(cut)) && word.test(s.slice(-1))) {
        const space = s.search(/\s\S*$/u);
        if (space >= 0 && s.length - space <= CUT_BACKOFF) s = s.slice(0, space);
    }
    return s.replace(/[\s.,;:!?]*$/u, '');
}

// The inline "…" / "↑" toggle, both call sites (app/resource/get.js and
// ExpandableText). Its tap target is at least 24x24 (the glyph alone was
// ~14 px wide): padding on every side, taken back by an equal negative margin
// -- the text around it is laid out exactly as findTextCut measured it, so the
// toggle still fits the line findTextCut kept room on.
export const CLAMP_TOGGLE_CLASS = 'text-w-cyan hover:underline cursor-pointer font-bold bg-transparent px-1.5 -mx-1.5 py-0.5 -my-0.5';
