import av from '../../lib/av';
import { localizeDates } from '../../lib/localDate';

// A function, not an arrow: lib/asyncView.js calls init.call(target) with no
// arguments, so the card root arrives as this.
av(function () { localizeDates(this); });
