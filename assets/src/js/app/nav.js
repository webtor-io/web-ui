import av from '../lib/av';

av(async function() {
    if (window.umami) {
        if (window._isNewUser) {
            window.umami.track('signup');
        }
        // The tier the account pays for ("user".tier), never a friend's gift.
        if (window._subscriptionStarted) {
            window.umami.track('subscription-started', {
                tier: window._subscriptionStarted,
            });
        }
    }
    // Nav quick-search dropzone: the label opens the picker natively (for=),
    // JS only submits the form once a file is chosen. Unlike the home-page
    // dropzone (lib/drop.js) there are no document-level drag/drop handlers —
    // hijacking every drop on every page is home-hero behavior, not nav's.
    const dropzone = this.querySelector('.nav-dropzone');
    if (dropzone) {
        dropzone.querySelector('.dropzone-input').addEventListener('change', function() {
            dropzone.requestSubmit();
        });
    }
    const self = this;
    window.addEventListener('auth', async function() {
        // Re-identify so the now-authed tier/is_authed/user_id/viewer props
        // refresh in session_data, once the new navbar has brought them
        // (partials/nav.html); the session is keyed by the hashed _sessionID
        // that every pageview and event also carries (lib/umami.js), so it is
        // the same Umami session before and after auth.
        await self.reload();
        if (window.umami && window._sessionID) {
            window.umami.identify(window._sessionID);
        }
    }, { once: true });
});

export {}

