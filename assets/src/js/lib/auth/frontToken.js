// needsSession: does this page start the SuperTokens SDK (app/auth.js)?
//
// The SDK, once started, asks /auth/session/refresh before the first request
// it intercepts whenever it cannot tell there is no session: no front token
// and no record of one (supertokens-website getLocalSessionState, MAY_EXIST).
// That is every guest who never signed in, on every page load -- a 401 in
// the console each time (2026-12 audit). The front token (sFrontToken) is the
// SDK's own cookie of a session it has seen, the same one the server reads
// (handlers/auth expiredFor). So: a page with one starts the SDK, and so does
// the refresh interstitial (#auth-refresh), whose whole job is the refresh.
// A guest's page does not: there is nothing to refresh, and the sign-in
// pages start the SDK themselves when they need it (lib/supertokens.js).
export function needsSession(doc) {
    let cookie = '';
    try { cookie = doc.cookie || ''; } catch (e) { /* cookies blocked: none */ }
    return /(?:^|;\s*)sFrontToken=[^;]/.test(cookie) || !!doc.getElementById('auth-refresh');
}
