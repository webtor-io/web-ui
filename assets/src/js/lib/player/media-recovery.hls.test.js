// The give-up against a REAL hls.js 1.6 stream controller: what a fake bus
// cannot show is that stopLoad() alone does not stop it. A fragment that
// failed to parse is still flushed after the fatal error's stopLoad(), which
// takes the controller from STOPPED back to IDLE, and BUFFER_FLUSHED then
// ticks it: the fragment is asked for again, loads, takes the card down and
// fails -- for as long as the page is open. Seen in Chrome with segments that
// have no keyframe of their own, played from the middle. node has no
// MediaSource, so the failing parse is the test's (fail, below); who asks for
// the next fragment is hls.js.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'https://webtor.io/res', pretendToBeVisual: true });
globalThis.window = dom.window;
globalThis.document = dom.window.document;
globalThis.self = dom.window;
Object.defineProperty(globalThis, 'navigator', { configurable: true, value: dom.window.navigator });

const { default: Hls } = await import('hls.js');
const { setupHlsEvents, HLS_CONFIG } = await import('./hls-manager.js');
const { createRecoveryPolicy } = await import('./stream-restart.js');

const PLAYLIST = '#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXT-X-PLAYLIST-TYPE:VOD\n'
    + Array.from({ length: 10 }, (_, i) => `#EXTINF:6.000,\nseg-${i}.ts\n`).join('') + '#EXT-X-ENDLIST\n';

// The playlist answers at once; a segment is only counted.
let segments = 0;
class Loader {
    constructor() {
        const t = () => ({ start: 0, first: 0, end: 0 });
        this.stats = { aborted: false, loaded: 0, total: 0, retry: 0, chunkCount: 0, bwEstimate: 0, loading: t(), parsing: t(), buffering: t() };
    }

    load(context, config, callbacks) {
        this.context = context;
        if (context.url.endsWith('.ts')) segments++;
        else setTimeout(() => callbacks.onSuccess({ url: context.url, data: PLAYLIST, code: 200 }, this.stats, context, null), 0);
    }

    abort() {}

    destroy() {}
}

test('real hls.js: a media error given up is one card, and nothing asks for the broken fragment again', async () => {
    const hls = new Hls({ ...HLS_CONFIG, loader: Loader, enableWorker: false });
    const sc = hls.streamController;
    const media = { currentTime: 20, readyState: 0, paused: false, buffered: { length: 0 }, addEventListener() {}, removeEventListener() {} };
    const shown = [];
    let hidden = 0;
    const policy = createRecoveryPolicy({
        restart: () => {}, stopLoad: () => hls.stopLoad(), hideCard: () => { hidden++; }, track: (n, d) => shown.push([n, d.reason]),
    });
    setupHlsEvents(hls, { now: () => 0, setInterval: () => 0, clearInterval: () => {} }, null, {
        now: () => 0, onMediaGiveUp: () => policy.mediaGiveUp(), onFilmLoaded: () => policy.resumed(),
    });
    // A fragment that loads and cannot be parsed, and hls.js's own flush
    // after it.
    const fail = () => {
        const frag = sc.fragCurrent;
        hls.trigger(Hls.Events.FRAG_LOADED, { frag, part: null, payload: new ArrayBuffer(0), networkDetails: null });
        hls.trigger(Hls.Events.ERROR, { type: Hls.ErrorTypes.MEDIA_ERROR, details: Hls.ErrorDetails.FRAG_PARSING_ERROR, fatal: true, error: new Error('Found no media in fragment'), frag });
        sc.state = 'PARSED'; // whatever the error did (base-stream-controller.ts updateLevelTiming)
        hls.trigger(Hls.Events.FRAG_BUFFERED, { frag, part: null, stats: frag.stats, id: 'main' });
        hls.trigger(Hls.Events.BUFFER_FLUSHED, { type: 'video' });
    };
    const attach = () => { sc.media = media; hls.startLoad(20); };
    try {
        hls.loadSource('https://webtor.io/index.m3u8');
        await new Promise((r) => setTimeout(r, 50));
        // Recovered, recovered with the codec swapped, given up -- and then
        // whatever hls.js asks for by itself fails the same way.
        for (let i = 0; i < 3; i++) { attach(); fail(); }
        for (let i = 0; i < 20 && sc.state === 'FRAG_LOADING'; i++) fail();
        assert.deepEqual(shown, [['player-recover-card-shown', 'media']], 'the card, once');
        assert.equal(hidden, 0, 'and it stays up');
        assert.equal(segments, 3, 'nothing asked for after the give-up');
        // Whatever starts loading for the viewer (a stall's startLoad, Play)
        // still does, and a fragment that arrives takes the card down.
        attach();
        assert.equal(segments, 4, 'startLoad loads again');
        hls.trigger(Hls.Events.FRAG_LOADED, { frag: sc.fragCurrent, part: null, payload: new ArrayBuffer(0), networkDetails: null });
        assert.equal(hidden, 1);
        // It fails too: the card again, and the give-up holds again.
        for (let i = 0; i < 20 && sc.state === 'FRAG_LOADING'; i++) fail();
        assert.equal(shown.length, 2, 'one card more, for one start more');
        assert.equal(segments, 4);
    } finally {
        hls.destroy();
    }
});
