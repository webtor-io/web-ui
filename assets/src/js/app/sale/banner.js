import av from '../../lib/av';
import { initPromoBanner } from '../../lib/promoBanner';
import { localizeDates } from '../../lib/localDate';

// partials/sale_banner.html: the sale strip is the promo banner under its own
// key (data-dismiss-key, the sale's end in it), hidden until that sale ends;
// its end into the viewer's zone. As app/gift/strip.js.
av(function () {
    initPromoBanner(this, this.dataset.dismissKey, Infinity);
    localizeDates(this);
});
