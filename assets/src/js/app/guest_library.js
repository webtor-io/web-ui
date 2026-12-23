import av from '../lib/av';
import celebrate from '../lib/celebrate';
import { trackImpressions } from '../lib/impression';

// guest-library-shown {n, compact}, declared on the banner of a guest's /lib
// (views/library/guest.html), and guest-library-merged {n}, on the strip after
// the library moved into the account (partials/guest_library/merged.html).
// Through av: see app/private_refusal.js.
av(function() {
    trackImpressions(this);
    // The account's first torrents: a finished step of the checklist.
    const strip = this.closest('[data-step-done]');
    if (strip) celebrate(strip);
});

export {}
