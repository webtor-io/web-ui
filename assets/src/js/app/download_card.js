import av from '../lib/av';
import { initNextStep } from '../lib/nextStep';
import { localizeDates } from '../lib/localDate';
// A view is known by its script's name (lib/asyncView.js), and a tab keeps the
// first code it ran for one: a card whose steps mean something new needs a new
// name, or tabs opened before the release would drive it with the old code.
// This one is the treatment's; the control group's marker keeps after_download.js.
// initNextStep returns its own teardown; av() calls it when the page around
// the card is redrawn.
let destroy = null;
av(function() {
    localizeDates(this); // until when a chosen title is open
    destroy = initNextStep(this);
}, function() {
    if (destroy) {
        destroy();
        destroy = null;
    }
});
