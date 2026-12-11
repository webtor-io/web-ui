import av from '../../lib/av';
av(async function() {
    const processAuth = (await import('./processAuth')).processAuth;
    const {verifyMagicLink} = await import('../../lib/auth/magicLink');
    const supertokens = await import('../../lib/supertokens');
    await verifyMagicLink(
        this,
        () => supertokens.magicLinkRequestedHere(window._CSRF),
        () => processAuth(this, 'verify', 'auth.progress.checkingMagicLink', 'handleMagicLinkClicked'),
    );
});

export {}
