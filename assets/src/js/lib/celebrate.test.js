// A finished step of the checklist: the toast has the emoji, confetti flies and
// cleans up after itself, and not at all for whoever asked for less motion.
import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body><div id="toast-container"></div></body>');
const prev = [global.window, global.document, global.requestAnimationFrame];
global.window = dom.window;
global.document = dom.window.document;
global.requestAnimationFrame = (fn) => fn();
after(() => { [global.window, global.document, global.requestAnimationFrame] = prev; });

test('a finished step: emoji and confetti, no confetti with reduced motion', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const { default: toast } = await import('./toast.js');
    let flown = 0;
    let reduced = false;
    dom.window.Element.prototype.animate = () => { flown++; };
    dom.window.matchMedia = () => ({ matches: reduced });

    toast.stepDone('Added');
    assert.equal(document.getElementById('toast-container').textContent, '🎉 Added');
    const box = document.querySelector('.confetti');
    assert.equal(box.getAttribute('aria-hidden'), 'true');
    assert.ok(flown > 0 && flown === box.children.length);
    t.mock.timers.tick(2600);
    assert.equal(document.querySelector('.confetti'), null);

    reduced = true;
    toast.stepDone('Saved');
    assert.equal(document.querySelector('.confetti'), null);
    assert.equal(document.getElementById('toast-container').lastChild.textContent, '🎉 Saved');
});
