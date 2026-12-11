import { init as initI18n, t, tf } from '../../lib/auth/i18n';
import { describeAuthError, failureKey } from '../../lib/auth/errors';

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
        e.error((await describeAuthError(err, {t, tf})).message);
    }
    e.close();
}
