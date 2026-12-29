import av from '../lib/av';
import { initNextStep } from '../lib/nextStep';
// A view is known by its script's name (lib/asyncView.js), and a tab keeps the
// first code it ran for one: a card whose steps mean something new needs a new
// name, or tabs opened before the release would drive it with the old code.
// initNextStep returns its own teardown; av() calls it when the page around
// the card is redrawn.
let destroy = null;
av(function() {
    destroy = initNextStep(this);
}, function() {
    if (destroy) {
        destroy();
        destroy = null;
    }
});
