import av from '../../lib/av';
import { localizeDates } from '../../lib/localDate';
import { trackImpressions } from '../../lib/impression';

// A function, not an arrow: lib/asyncView.js calls init.call(target) with no
// arguments, so the card root arrives as this. The impression is counted on
// the declined notice alone, not on this: private_refusal.js already counts
// the card's link flashes, and the root would count them twice.
av(function () {
    localizeDates(this);
    trackImpressions(this.querySelector('[data-umami-impression="profile-payment-declined-shown"]'));
});
