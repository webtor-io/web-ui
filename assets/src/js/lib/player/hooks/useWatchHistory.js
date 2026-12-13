import { useState, useEffect, useRef, useCallback } from 'preact/hooks';

const SAVE_INTERVAL = 15000; // 15 seconds
const MIN_POSITION_CHANGE = 5; // minimum seconds change before sending update
// A position in the first half-minute is not a place to come back to: it is a
// viewer who looked in and left, and "Continue from 0:12?" on their return is
// a question about nothing (owner, 2026-09-20). Not saved, and not offered if
// an older build saved one. Exactly 0 is different -- that is "Start over"
// resetting a real position (forceSendPosition) and always goes through.
export const MIN_SAVED_POSITION = 30;
export const worthSaving = (pos) => pos >= MIN_SAVED_POSITION;

// A tab playing for hours can outlive the web-ui session its CSRF token was
// issued for, and then every later save got the same 400 until a reload. That
// 400 carries the session's current token (handlers/session); taking it here
// loses one save instead of the rest of the evening. window._CSRF is read at
// each send, the SuperTokens refresh included (lib/supertokens.js). The
// page's forms hold the old token in their _csrf, which gin-csrf reads before
// the header: they get the fresh one too. Here and not in the async
// wrapper, which cannot tell which of the two is older -- a form swapped in
// after the session changed holds the newer one.
const takeFreshCSRF = (res) => {
    const token = res.status === 400 && res.headers.get('X-CSRF-Token');
    if (!token) return;
    window._CSRF = token;
    for (const i of document.querySelectorAll('input[name="_csrf"]')) i.value = token;
};

/**
 * Hook for tracking watch position and fetching resume position.
 * - On mount: fetches saved position from server
 * - During playback: sends position updates every 15s
 * - On pause/visibilitychange: sends current position
 * - Returns resumePosition (null until fetched)
 */
// `creditsAtRef`: where the credits begin, once the player knows
// (credits.js). Sent along so the server's "watched" agrees with the moment
// the player offers the next episode -- models.IsWatched.
const withCredits = (payload, creditsAtRef) => {
    const at = creditsAtRef && creditsAtRef.current;
    return typeof at === 'number' && at > 0 ? { ...payload, credits_at: at } : payload;
};

// `resumeFrom`: a position this player already has from its own restart
// (stream-restart.js takeNote) -- the one to resume from, exactly, without
// asking the server (whose copy is 15 s old at best, absent for a viewer
// without an account, and never under 30 s).
export function useWatchHistory(videoRef, { resourceID, path, currentTime, duration, playing, paused, creditsAtRef, resumeFrom }) {
    const [resumePosition, setResumePosition] = useState(null);
    const [resumeReady, setResumeReady] = useState(false);
    const lastSentPositionRef = useRef(0);
    const lastSentTimeRef = useRef(0);
    const currentTimeRef = useRef(0);
    const durationRef = useRef(0);
    const playingRef = useRef(false);
    const pausedRef = useRef(false);

    // Keep refs in sync
    currentTimeRef.current = currentTime;
    durationRef.current = duration;
    playingRef.current = playing;
    pausedRef.current = !!paused;

    // Fetch saved position on mount
    useEffect(() => {
        if (typeof resumeFrom === 'number') {
            if (resumeFrom > 0) setResumePosition(resumeFrom);
            setResumeReady(true);
            return;
        }
        if (!resourceID || !path) {
            setResumeReady(true);
            return;
        }
        fetch(`/watch/position?resource-id=${encodeURIComponent(resourceID)}&path=${encodeURIComponent(path)}`)
            .then(r => {
                if (r.ok) return r.json();
                return null;
            })
            .then(data => {
                // Nothing saved is 200 {} (handlers/watch_history
                // positionBody; a 404 before 2026-12), 204 to a viewer
                // without an account (no JSON: the catch): no position.
                if (data && worthSaving(data.position) && data.duration > 0) {
                    // Don't resume a finished file: 90%, or past the credits
                    // as the server saw them (models.IsWatched).
                    if (!data.watched && data.position / data.duration < 0.9) {
                        setResumePosition(data.position);
                    }
                }
            })
            .catch(() => {})
            .finally(() => setResumeReady(true));
    }, [resourceID, path]);

    // Send position to server
    const sendPosition = useCallback((pos, dur) => {
        if (!resourceID || !path || dur <= 0 || !worthSaving(pos)) return;
        const now = Date.now();
        const posDelta = Math.abs(pos - lastSentPositionRef.current);
        const timeDelta = now - lastSentTimeRef.current;

        // Debounce: skip if position changed < 5s and last sent < 5s ago
        if (posDelta < MIN_POSITION_CHANGE && timeDelta < SAVE_INTERVAL) return;

        lastSentPositionRef.current = pos;
        lastSentTimeRef.current = now;

        const body = JSON.stringify(withCredits({
            resource_id: resourceID,
            path,
            position: pos,
            duration: dur,
        }, creditsAtRef));

        fetch('/watch/position', {
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-CSRF-TOKEN': window._CSRF || '',
            },
            body,
            keepalive: true,
        }).then(takeFreshCSRF).catch(() => {});
    }, [resourceID, path]);

    // Periodic save during playback
    useEffect(() => {
        if (!resourceID || !path) return;

        const interval = setInterval(() => {
            if (playingRef.current && durationRef.current > 0 && !pausedRef.current) {
                sendPosition(currentTimeRef.current, durationRef.current);
            }
        }, SAVE_INTERVAL);

        return () => clearInterval(interval);
    }, [resourceID, path, sendPosition]);

    // Save on pause
    useEffect(() => {
        if (!playing && duration > 0 && currentTime > 0 && !paused) {
            sendPosition(currentTime, duration);
        }
    }, [playing]);

    // Save when the tab is hidden -- which is also the last event a closing
    // tab fires that can still send: sendPosition's PUT is keepalive. (There
    // used to be a sendBeacon on beforeunload as well. A beacon cannot carry
    // the CSRF header and /watch/position has no POST route, so every one of
    // them -- ~2k a day -- was a 400 that saved nothing.)
    useEffect(() => {
        if (!resourceID || !path) return;

        const onVisibilityChange = () => {
            if (document.hidden && playingRef.current && durationRef.current > 0 && !pausedRef.current) {
                sendPosition(currentTimeRef.current, durationRef.current);
            }
        };

        document.addEventListener('visibilitychange', onVisibilityChange);
        return () => document.removeEventListener('visibilitychange', onVisibilityChange);
    }, [resourceID, path, sendPosition]);

    // Force-send position (bypasses debounce and paused flag) — use after seek
    const forceSendPosition = useCallback((pos, dur) => {
        if (!resourceID || !path || dur <= 0) return;
        lastSentPositionRef.current = pos;
        lastSentTimeRef.current = Date.now();
        const body = JSON.stringify(withCredits({ resource_id: resourceID, path, position: pos, duration: dur }, creditsAtRef));
        fetch('/watch/position', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-TOKEN': window._CSRF || '' },
            body,
            keepalive: true,
        }).then(takeFreshCSRF).catch(() => {});
    }, [resourceID, path]);

    return { resumePosition, resumeReady, forceSendPosition };
}
