import { trackImpressions } from './impression';

const STORAGE_KEY = 'promo-dismissed';
const RESHOW_DAYS = 14;

// key and reshowDays: the promo's by default; a Friends Pass strip passes its
// own key and Infinity (app/gift/strip.js) — hidden for good, the promo untouched.
export function initPromoBanner(banner, key = STORAGE_KEY, reshowDays = RESHOW_DAYS) {
    const dismissed = localStorage.getItem(key);
    if (dismissed && (Date.now() - Number(dismissed)) < reshowDays * 24 * 60 * 60 * 1000) {
        banner.style.display = 'none';
    } else {
        // promo-shown (data-umami-impression on the banner): the banner's
        // clicks (`promo`) had no denominator. A dismissed one is not shown.
        trackImpressions(banner);
    }
    const btn = banner.querySelector('[data-promo-dismiss]');
    if (btn) {
        btn.addEventListener('click', function(e) {
            e.preventDefault();
            banner.style.display = 'none';
            localStorage.setItem(key, String(Date.now()));
        });
    }
}
