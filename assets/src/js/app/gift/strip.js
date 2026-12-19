import av from '../../lib/av';
import { initPromoBanner } from '../../lib/promoBanner';
import { localizeDates } from '../../lib/localDate';

// partials/gift/strips.html: a Friends Pass strip is the promo banner under
// its own key (data-dismiss-key), hidden for good once dismissed; the date
// into the viewer's zone. A function, not an arrow: lib/asyncView.js calls
// init.call(target), so the strip arrives as this.
av(function () {
    initPromoBanner(this, this.dataset.dismissKey, Infinity);
    localizeDates(this);
});
