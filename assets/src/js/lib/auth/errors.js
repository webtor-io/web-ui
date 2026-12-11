// web-ui's CSRF middleware (handlers/session) answers 400 with this body when
// the page's token does not belong to the session the request carries: the
// session cookie was dropped, expired or failed its signature check. The SDK
// throws the raw Response for any status >= 300, and over HTTP/2 its
// statusText is empty, so without this check the viewer saw "unknown error".
const CSRF_MISMATCH_BODY = 'CSRF token mismatch';

const RELOAD_MARK = 'auth.csrfReloadAt';
const RELOAD_WINDOW_MS = 60 * 1000;

export async function isCsrfMismatch(err) {
    if (!err || err.status !== 400 || typeof err.clone !== 'function') return false;
    try {
        return (await err.clone().text()).trim() === CSRF_MISMATCH_BODY;
    } catch {
        return false;
    }
}

// A reloaded page brings a fresh session and token, so one reload is the fix.
// A second mismatch within the window means reloading does not help, and the
// viewer gets a message instead of a reload loop. Without storage there is no
// way to tell the second time from the first, so no reload either -- unless
// the caller says a reload is the only way forward (withoutStorage), as after
// a successful session refresh. Each mark is its own window, so one kind of
// reload never uses up another's.
export function claimReload(storage, now, mark = RELOAD_MARK, withoutStorage = false) {
    try {
        const last = Number(storage.getItem(mark));
        if (last && now - last < RELOAD_WINDOW_MS) return false;
        storage.setItem(mark, String(now));
        return true;
    } catch {
        return withoutStorage;
    }
}

// Returns the message for the progress entry and whether the page is about to
// reload. env is injectable for tests.
export async function describeAuthError(err, {t, tf}, env = {}) {
    const {
        storage = globalThis.sessionStorage,
        now = Date.now(),
        reload = () => globalThis.location.reload(),
        reloadDelayMs = 1500,
    } = env;
    if (await isCsrfMismatch(err)) {
        if (claimReload(storage, now)) {
            setTimeout(reload, reloadDelayMs);
            return {message: t('auth.progress.sessionExpiredReloading'), reloading: true};
        }
        return {message: t('auth.progress.sessionExpired'), reloading: false};
    }
    // As they come: the log reads in sentences (lib/progressLog.js), not as
    // a lowercase console.
    if (err?.statusText) return {message: err.statusText, reloading: false};
    if (err?.message) return {message: err.message, reloading: false};
    if (err?.status) return {message: tf('auth.progress.requestFailed', err.status), reloading: false};
    return {message: t('auth.progress.unknownError'), reloading: false};
}

// The message key for a status other than OK that the SDK answered with.
export function failureKey(name, status) {
    if (status === 'RESTART_FLOW_ERROR') return 'auth.progress.magicLinkExpired';
    // The server refuses an address the provider has not verified this way
    // (services/auth verifiedEmailOnly).
    if (status === 'NO_EMAIL_GIVEN_BY_PROVIDER') return 'auth.progress.emailNotConfirmed';
    return `auth.progress.${name}Failed`;
}
