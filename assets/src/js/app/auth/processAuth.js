import { init as initI18n, t, tf } from '../../lib/auth/i18n';
import { describeAuthError, failureKey } from '../../lib/auth/errors';
import { moveEntry } from '../../lib/historySeed';
import { langPath } from '../../lib/i18n';

export async function processAuth(el, name, descriptionKey, action) {
    const here = window.location.href;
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
            // Before the address changes: the navbar asks for itself at it.
            window.dispatchEvent(new CustomEvent('auth'));
            // A sign-in page's address holds a code that works once. Left in
            // the history, Back ran the page again: the code was refused, and
            // a signed-in viewer read that the sign-in had failed. So the page
            // they go on to takes its entry, and home does if they stay here.
            // Gone elsewhere meanwhile, the entry is that other page's.
            const r = el.querySelector('a#return-url');
            const stayed = window.location.href === here;
            if (stayed && r) {
                if (moveEntry(r.href, true)) r.setAttribute('data-async-push-state', 'false');
                r.click();
            } else if (stayed && name !== 'logout') {
                moveEntry(langPath('/'), false);
            }
        } else {
            e.error(t(failureKey(name, res.status)));
        }
    } catch (err) {
        e.error((await describeAuthError(err, {t, tf})).message);
    }
    e.close();
}
