import av from '../../lib/av';
import { localizeDates } from '../../lib/localDate';
import { trackImpressions } from '../../lib/impression';
import { markCopied } from '../../lib/giftCopied';

// The Friends Pass giver block (partials/profile/gift.html): dates into the
// viewer's zone, gift-block-shown, and the copy buttons. "Copied" comes from
// the server (data-copied-text); without navigator.clipboard the URL stays in
// its readonly field. A function, not an arrow: lib/asyncView.js calls
// init.call(target), so the block arrives as this.
av(function () {
    localizeDates(this);
    trackImpressions(this);
    for (const btn of this.querySelectorAll('[data-gift-copy]')) {
        btn.addEventListener('click', async () => {
            if (!navigator.clipboard) return;
            try {
                await navigator.clipboard.writeText(btn.dataset.giftCopy);
            } catch (e) {
                return;
            }
            markCopied(btn);
            if (window.umami) window.umami.track('gift-link-copy');
        });
    }
});
