import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { initOnboardingChecklist } from './onboardingChecklist.js';

// The impression is reported once per module instance, so the order matters:
// the hidden card first, and only the case after it counts one.
test('an arbiter-hidden card is not counted', () => {
    const { window } = new JSDOM('<!doctype html><div id="onboarding-checklist" data-hint="onboarding"'
        + ' data-hint-hidden hidden data-onboarding-arm="treatment"></div>');
    const calls = [];
    window.umami = { track: (...args) => calls.push(args) };
    globalThis.window = window;

    initOnboardingChecklist(window.document.getElementById('onboarding-checklist'));

    assert.deepEqual(calls, []);
});

test('onboarding-shown carries the arm of the card', () => {
    const { window } = new JSDOM('<!doctype html><div id="onboarding-checklist" data-onboarding-done="1"'
        + ' data-onboarding-total="3" data-onboarding-locked="2" data-onboarding-arm="control"></div>');
    const calls = [];
    window.umami = { track: (...args) => calls.push(args) };
    globalThis.window = window;

    initOnboardingChecklist(window.document.getElementById('onboarding-checklist'));

    assert.deepEqual(calls, [['onboarding-shown', { done: 1, total: 3, locked: 2, arm: 'control' }]]);
});
