import av from '../../lib/av';
import { initPromoBanner } from '../../lib/promoBanner';
import { localizeDates } from '../../lib/localDate';

// partials/sale_banner.html: the sale strip is the promo banner under its own
// key (data-dismiss-key, the sale's end in it), hidden until that sale ends;
// its end into the viewer's zone. As app/gift/strip.js.

// Signed in or out in the page (app/auth/processAuth.js): the strip was drawn
// for the viewer before, and a member must not keep it. The next async answer
// draws it again for whoever is there now (layout.js, key salebanner). Once
// per page, not per strip: looked up when it fires.
window.addEventListener('auth', () => {
    const b = document.getElementById('sale-banner');
    if (b) b.style.display = 'none';
});
av(function () {
    initPromoBanner(this, this.dataset.dismissKey, Infinity);
    localizeDates(this);
});
