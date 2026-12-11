import { init as initI18n, t, tf } from '../../lib/auth/i18n';

// The message for a status other than OK that the SDK answered with.
export function failureKey(name, status) {
    if (status === 'RESTART_FLOW_ERROR') return 'auth.progress.magicLinkExpired';
    // The server refuses an address the provider has not verified this way
    // (services/auth verifiedEmailOnly).
    if (status === 'NO_EMAIL_GIVEN_BY_PROVIDER') return 'auth.progress.emailNotConfirmed';
    return `auth.progress.${name}Failed`;
}

export async function processAuth(el, name, descriptionKey, action) {
    await initI18n();
    const initProgressLog = (await import('../../lib/progressLog')).initProgressLog;
    const pl = initProgressLog(el.querySelector('.progress-alert'));
    pl.clear();
    const e = pl.inProgress(name, t(descriptionKey));
    const supertokens = (await import('../../lib/supertokens'));
    try {
        const res = await supertokens[action](window._CSRF);
        if (!res || res.status === 'OK') {
            e.done(t(`auth.progress.${name}Successful`));
            window.dispatchEvent(new CustomEvent('auth'));
            const r = el.querySelector('a#return-url');
            if (r) {
                r.click();
            }
        } else {
            e.error(t(failureKey(name, res.status)));
        }
    } catch (err) {
        const {describeAuthError} = await import('../../lib/auth/errors');
        e.error((await describeAuthError(err, {t, tf})).message);
    }
    e.close();
}
