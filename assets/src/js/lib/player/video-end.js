// Umami video-end: a file played to its end, and how much of it was played
// (docs/analytics.md, "Next steps"). Player.jsx listens and keeps the count.

// kind: the file card's data-end-kind ('' without a card); next: the player's
// next file, or null; played and duration in seconds of the file. The card can
// be the previous file's (a move to the next one in fullscreen leaves the page
// as it was: next-item-go.js scheduleSync), so between episodes the player's
// own `next` decides, not the card. null: not an end to count.
export function videoEndProps({ kind, next, played, duration }) {
    if (!kind || !Number.isFinite(duration) || duration <= 0) return null;
    if (kind !== 'demo') {
        if (next) kind = 'episode';
        else if (kind === 'episode') kind = 'last-episode';
    }
    return { kind, watched: Math.min(100, Math.round(played / duration * 10) * 10) };
}
