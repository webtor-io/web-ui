import av from '../../lib/av';
import { localizeDates } from '../../lib/localDate';
import { trackImpressions } from '../../lib/impression';
import { wireCopies } from '../../lib/giftCopied';

// /gift/<code> (views/gift/get.html): dates into the viewer's zone, then
// gift-page-shown and gift-refused-shown, and the copy button on a giver's
// own link. A function, not an arrow: lib/asyncView.js calls
// init.call(target), so the page root arrives as this.
av(function () {
    localizeDates(this);
    trackImpressions(this);
    wireCopies(this);
});
