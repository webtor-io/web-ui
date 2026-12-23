import av from '../lib/av';
import { initNextStep } from '../lib/nextStep';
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
