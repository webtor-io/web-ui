import test from 'node:test';
import assert from 'node:assert/strict';

// lib/i18n.js, which processAuth.js imports, reads this webpack constant on
// import.
globalThis.__SUPPORTED_LOCALES__ = ['en'];
const {failureKey} = await import('./processAuth.js');

// A Google account whose address Google has not verified is refused by the
// server with this status; the viewer is told why, not "login failed".
test('NO_EMAIL_GIVEN_BY_PROVIDER says the provider did not confirm the email', () => {
    assert.equal(failureKey('callback', 'NO_EMAIL_GIVEN_BY_PROVIDER'), 'auth.progress.emailNotConfirmed');
});

test('other statuses keep their messages', () => {
    assert.equal(failureKey('verify', 'RESTART_FLOW_ERROR'), 'auth.progress.magicLinkExpired');
    assert.equal(failureKey('callback', 'SIGN_IN_UP_NOT_ALLOWED'), 'auth.progress.callbackFailed');
});
