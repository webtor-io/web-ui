import av from '../lib/av';
import { trackImpressions } from '../lib/impression';

// guest-library-shown {n, compact}, declared on the banner of a guest's /lib
// (views/library/index.html), and guest-library-merged {n}, on the strip after
// the library moved into the account (partials/guest_library/merged.html).
// Through av: see app/private_refusal.js.
av(function() {
    trackImpressions(this);
});

export {}
