import av from '../lib/av';
import { trackImpressions } from '../lib/impression';
import { localizeDates } from '../lib/localDate';

// private-refused-shown {code, reason} (S29), declared on the refusal card
// (partials/private/refusal), and in the Vault modal its refusal, the offer of
// the free copy (reward-offered) and the date of one already taken. Through
// av, so it runs once layout.js has set window.umami: on a full page load as
// well as after an async swap.
av(function() {
    trackImpressions(this);
    localizeDates(this);
});

export {}
