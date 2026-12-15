import { render } from 'preact';
import { useEffect, useMemo, useRef } from 'preact/hooks';
import { t, tf } from './i18n';
import { rebindAsync } from '../async';

// The player's buffering label and the cards behind it (docs/player.md
// "Buffering label"; buffering-label.js says when it is the lock). Design:
// the canvas "Плеер: буферизация вместо спиннера", variant A (owner,
// 2026-09-26). The lock and its card take the label the transfer status
// published (lib/transferStatus.js playerLabel) or, once the viewer has
// answered the grace popup and before the status has spoken, the one the
// stream job rendered on the player (buffering-label.js answerLabel) -- the
// same shape, { rate, title, sub, cta: { label, note, url }, props }, and the
// same words. The slow start's pill and card (owner, 2026-12-12: as the lock)
// take the file card's template (SlowCard). None has a text, number or URL
// of its own.

// 3.5 of 24 at 14 px is a 2 px line: at 3 (1.75 px) the ring blurred at 1x
// (gallery, 2026-12-12; an icon of 16 px or less is drawn with 2 px).
function Spinner() {
    return (
        <svg class="wt-buffering-spin" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <circle cx="12" cy="12" r="9" stroke="currentColor" stroke-opacity=".25" stroke-width="3.5" />
            <path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" stroke-width="3.5" stroke-linecap="round" />
        </svg>
    );
}

// 3.7 of 24 at its 13 px: 2 px (2.2 drew 1.19 px); 2.16 px at 14 as the
// upsell pill's lock (Player.jsx).
export function LockIcon() {
    return (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="5" y="11" width="14" height="10" rx="2" />
            <path d="M8 11V7a4 4 0 0 1 8 0v4" />
        </svg>
    );
}

// 4 of 24 at its 12 px is a 2 px line (2.5 drew 1.25 px; owner, 2026-12-12:
// an icon of 16 px or less is drawn with 2 px).
function ChevronIcon() {
    return (
        <svg class="wt-buffering-chev" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M9 5l7 7-7 7" />
        </svg>
    );
}

// The status's bolt (partials/resource/status.html #tx-i-bolt), inline: the
// card must not depend on a sprite somewhere else on the page.
function BoltIcon({ cls }) {
    return (
        <svg class={cls} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
            <path fill-rule="evenodd" clip-rule="evenodd" d="M14.615 1.595a.75.75 0 0 1 .359.852L12.982 9.75h7.268a.75.75 0 0 1 .548 1.262l-10.5 11.25a.75.75 0 0 1-1.272-.71l1.992-7.302H3.75a.75.75 0 0 1-.548-1.262l10.5-11.25a.75.75 0 0 1 .913-.143Z" />
        </svg>
    );
}

// 3 of 24 at its 16 px: 2 px.
function CloseIcon() {
    return (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" aria-hidden="true">
            <path d="M6 6l12 12M18 6L6 18" />
        </svg>
    );
}

// The slow card's marks, in the bolt's place: a clock (taking long), a
// warning (could not start). 20 px, 2.4 of 24: 2 px.
function ClockIcon() {
    return (
        <svg class="tx-bolt" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="9" />
            <path d="M12 7v5l3 2" />
        </svg>
    );
}

function AlertIcon() {
    return (
        <svg class="tx-bolt" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="9" />
            <path d="M12 7.5v5M12 16.5h.01" />
        </svg>
    );
}

// The player's own click (play/pause, tap-seek) and double-click
// (fullscreen) are on its container, and its keys on the document: nothing
// here reaches them -- the card, on the page, would bubble its keys to the
// document too.
const stop = (e) => e.stopPropagation();

// BufferingPill: without a label or a slow start, "Buffering" -- a status
// line the picture takes the clicks through, as it did through the spinner.
// Otherwise a button that opens a card, its chevron saying there is more (it
// goes while the card, the more, is open):
//   - the lock (`label`): "Buffering | lock 5 Mbps", the viewer's cap -- it
//     wins over a slow start, its cause known and its card the fix;
//   - `slow` 'slow' (player-dead, Player.jsx): "Buffering | Taking long to
//     start", the spinner going on -- a slow swarm is legitimate;
//   - `slow` 'failed': "Couldn't start" in the error tone, no spinner.
// Not a live region itself: the player says it (Player.jsx
// data-buffering-live).
export function BufferingPill({ label, slow = null, open = false, onToggle }) {
    if (!label && !slow) {
        return (
            <span class="wt-buffering-pill">
                <Spinner />
                {t('player.buffering')}
            </span>
        );
    }
    const kind = label ? 'cap' : slow;
    return (
        <button type="button" class={`wt-buffering-pill wt-buffering-pill--${kind}`}
            aria-expanded={open ? 'true' : 'false'} aria-label={label ? tf('player.bufferingCap', label.rate) : undefined}
            onClick={(e) => { stop(e); onToggle(); }} onDblClick={stop}>
            {kind !== 'failed' && <Spinner />}
            {kind !== 'failed' && <span class="wt-buffering-word">{t('player.buffering')}</span>}
            {kind !== 'failed' && <span class="wt-buffering-sep" aria-hidden="true" />}
            {label && <span class="wt-buffering-cap"><LockIcon />{label.rate}</span>}
            {kind === 'slow' && <span class="wt-buffering-slow">{t('player.slowStart')}</span>}
            {kind === 'failed' && t('player.startFailed')}
            {!open && <ChevronIcon />}
        </button>
    );
}

// A page that is fullscreen hides everything on it but the fullscreen
// element: out of it, for a card's fallback below and for a slow card's way
// on that needs the page.
function leaveFullscreen(doc) {
    const exit = doc.exitFullscreen || doc.webkitExitFullscreen;
    if ((doc.fullscreenElement || doc.webkitFullscreenElement) && exit) {
        Promise.resolve(exit.call(doc)).catch(() => {});
    }
}

// CardDialog: the box of the player's cards (the lock's, the slow start's)
// in a native <dialog class="modal">, opened with showModal() like the
// player's other popups (#subtitles, #embed, the grace popup #grace-cta in
// stream_video.html). The top layer: centred on the screen with the page
// dimmed behind it, never cut by the player's rounded overflow:hidden frame
// (the owner's stage screenshot, 2026-09-26: the card inside the player was
// cut off), and over a fullscreen player -- the top layer is above the
// fullscreen element. The box is the transfer status's stream plan box
// (.tx-pbox, partials/resource/status.html) with a close ×.
//
// Mounted open. The viewer closes it: its X, Esc (`cancel`), a click beside
// it (the backdrop form, as #subtitles has), or a way on in it. Each asks the
// owner, onClose, to unmount it, and the unmount closes the dialog: one way
// out, however it was asked for. onClose is told how for the first three:
// 'x', 'esc' (Esc, or the system's back gesture: a close request, `cancel`),
// 'backdrop'; the browser's own `close` after it says nothing more. Focus starts on the box itself (tabindex
// -1, no ring): no ring on a button the viewer did not reach by keyboard; Tab
// reaches them all. Without showModal (jsdom; a browser without <dialog>) it
// is shown by DaisyUI's .modal-open class instead. The upsell's card is one
// too (Player.jsx), mounted in the player's own tree: a modal dialog is in
// the top layer wherever it sits.
export function CardDialog({ title, cls, verdict, onClose, children }) {
    const dialogRef = useRef(null);
    const boxRef = useRef(null);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    useEffect(() => {
        const el = dialogRef.current;
        if (!el) return undefined;
        if (typeof el.showModal === 'function') {
            if (!el.open) el.showModal();
        } else {
            // A plain element on the page, outside the fullscreen stage,
            // would stay invisible there: leave fullscreen first, as the
            // grace popup's fallback does (Player.jsx).
            leaveFullscreen(el.ownerDocument);
            el.classList.add('modal-open');
        }
        // showModal() focuses the autofocus box itself; the fallback does not.
        if (boxRef.current && el.ownerDocument.activeElement !== boxRef.current) {
            boxRef.current.focus({ preventScroll: true });
        }
        // Esc: the close, as the X. Closed any other way (the browser's own
        // close request), the same.
        const onCancel = (e) => {
            e.preventDefault();
            onCloseRef.current('esc');
        };
        const onNativeClose = () => onCloseRef.current();
        el.addEventListener('cancel', onCancel);
        el.addEventListener('close', onNativeClose);
        return () => {
            el.removeEventListener('cancel', onCancel);
            el.removeEventListener('close', onNativeClose);
            // Closed is unmounted: out of the top layer while still in the
            // document, so the browser hands focus back to where it was.
            if (typeof el.close === 'function' && el.open) el.close();
        };
    }, []);
    return (
        <dialog ref={dialogRef} class="modal wt-cap-dialog" aria-label={title}
            onClick={stop} onDblClick={stop} onKeyDown={stop}>
            <div ref={boxRef} class={`modal-box tx-pbox wt-cap-card${cls ? ` ${cls}` : ''}`} data-verdict={verdict} tabindex="-1" autofocus>
                <button type="button" class="wt-cap-card-x" aria-label={t('player.close')} onClick={() => onCloseRef.current('x')}>
                    <CloseIcon />
                </button>
                {children}
            </div>
            {/* A click beside the card closes it (#subtitles' backdrop: a form
                behind the box across the dialog). Closed here rather than by
                the form's submit, which jsdom does not do. The mouse's way
                out only: an invisible screen-sized button was a Tab stop
                after the card's button and read out as "close" in English in
                every locale -- the × and Esc are the keyboard's. */}
            <form method="dialog" class="modal-backdrop">
                <button tabindex="-1" aria-hidden="true" onClick={(e) => { e.preventDefault(); onCloseRef.current('backdrop'); }}>close</button>
            </form>
        </dialog>
    );
}

// CapCard: the lock's card -- the stream plan box itself, its words the
// box's, its link the player's own surface (/trial?from=player-label).
// Mounted with the label as it was when the viewer opened it: it stays open,
// and says what it said, when the film plays again, the status takes its
// word back or the next file's player replaces this one (owner, 2026-09-26)
// -- only the viewer closes it, its button too (the trial opens in a new
// tab). Its owner is the page, not a player (openCapCard below).
export function CapCard({ label, onClose }) {
    const p = label.props || {};
    return (
        <CardDialog title={label.title} onClose={onClose}>
            <div class="tx-pl">
                <BoltIcon cls="tx-bolt" />
                <div class="wt-cap-card-text">
                    <div class="tx-pt">{label.title}</div>
                    {label.sub && <div class="tx-ps">{label.sub}</div>}
                </div>
            </div>
            <div class="tx-pr">
                <a class="tx-sbtn" href={label.cta.url} target="_blank" rel="noopener"
                    data-umami-event="donate-player-label" data-umami-event-ctx={p.ctx || ''}
                    data-umami-event-location={p.location || ''} data-umami-event-auth={p.auth || ''}
                    data-umami-event-state={p.state || ''} data-umami-event-tier={p.tier || ''}
                    data-umami-event-target={p.target || ''} data-umami-event-source={p.source || ''}
                    onClick={() => onClose()}>
                    <BoltIcon />
                    <span>{label.cta.label}</span>
                </a>
                {label.cta.note && <span class="tx-pn">{label.cta.note}</span>}
            </div>
        </CardDialog>
    );
}

// PageCardHTML: the markup of a page's card (Player.jsx pageCard), its links
// bound as the page's are. It is drawn after the page's async binding
// (lib/async.js), so a link with data-async-target is bound here, as a swap
// binds what it puts in (loadAsyncView): unbound, "Try your own link" reloaded
// the whole page (owner, 2026-12-13). The link's handler stops the click
// there: a way on that must hear it listens in the capture phase (SlowCard).
export function PageCardHTML({ html, ...rest }) {
    const ref = useRef(null);
    useEffect(() => { if (ref.current) rebindAsync(ref.current); }, [html]);
    return <div ref={ref} {...rest} dangerouslySetInnerHTML={{ __html: html }} />;
}

// SlowCard: the slow start's card (the slow pill's, Player.jsx), in the same
// box (owner, 2026-12-12: as the lock). Its words and ways on are the file
// card's own (partials/file.html <template data-slow-start>, `html`, read by
// the player at player-dead): the verdict's title -- "taking long", or
// "could not start" in red -- and its row, Download [size], Try again,
// Report (Umami player-slow-action, Umami's own click). Each way on needs the
// page (the download dialog, the new job's log, the support page): out of
// fullscreen first, and the card closes -- a task later, after the click has
// done its work: a <button form=…> taken out of the document has no form
// and submits nothing. Heard in the capture phase: the report link's async
// handler stops its click (PageCardHTML). SAFETY: same-origin markup the
// server's html/template escaped, as the async swaps put into the page.
export function SlowCard({ verdict, html, onClose }) {
    const { title, row } = useMemo(() => {
        const tpl = document.createElement('template');
        tpl.innerHTML = html;
        const words = tpl.content.querySelector(`[data-slow-title="${verdict}"]`);
        const ways = tpl.content.querySelector('.wt-page-card-row');
        return { title: words ? words.textContent : '', row: ways ? ways.outerHTML : '' };
    }, []);
    const onWay = (e) => {
        if (!e.target.closest('a, button')) return;
        leaveFullscreen(document);
        setTimeout(() => onClose());
    };
    return (
        <CardDialog title={title} cls="wt-slow-card" verdict={verdict} onClose={onClose}>
            <div class="tx-pl">
                {verdict === 'failed' ? <AlertIcon /> : <ClockIcon />}
                <div class="wt-cap-card-text">
                    <div class="tx-pt">{title}</div>
                </div>
            </div>
            <PageCardHTML class="tx-pr" onClickCapture={onWay} html={row} />
        </CardDialog>
    );
}

// The cards are the page's, not the player's. Rendered inside the player the
// lock's went with it: moving to the next file destroys the player it was
// opened from and mounts another on the same stage (next-item-go.js
// mountOnStage, destroyPlayer({ keepStage: true })), and a card opened while
// the next file loaded -- or at a stall near the end, before autoplay moved
// on under it -- vanished with nobody closing it (review, 2026-09-27). So
// each has a root of its own on <body>: a top-layer dialog is on top
// wherever it sits in the document, over a fullscreen stage as the grace
// popup is. The lock's: only the viewer closes it (CapCard above); leaving
// the page does too (destroyPlayer without keepStage). The slow start's
// goes when its words stop being true -- the player starts after all, or
// goes (Player.jsx: player-revived, the first canplay, destroyPlayer).
//
// One card at a time: neither opens while the other is up.
//
// Their state is the document's (CLAUDE.md: shared JS state lives in the DOM
// or on window, not in a module): open is "its host is on the page"
// (data-card cap | slow), and a change is said with a `player_card` event on
// window -- the player on screen, whichever one it is by then, reads it for
// its pill's open state.
const CARD_HOST = 'wt-player-card-host';
const CARD_EVENT = 'player_card';

const cardHost = (kind) => document.querySelector(kind ? `.${CARD_HOST}[data-card="${kind}"]` : `.${CARD_HOST}`);

function openCard(kind, card) {
    if (cardHost()) return false;
    const host = document.createElement('div');
    host.className = CARD_HOST;
    host.dataset.card = kind;
    document.body.appendChild(host);
    render(card, host);
    window.dispatchEvent(new CustomEvent(CARD_EVENT));
    return true;
}

function closeCard(kind) {
    const host = cardHost(kind);
    if (!host) return;
    // Unmounted while still in the document: CardDialog's cleanup closes the
    // dialog out of the top layer, and the browser hands focus back.
    render(null, host);
    host.remove();
    window.dispatchEvent(new CustomEvent(CARD_EVENT));
}

export const capCardOpen = () => !!cardHost('cap');
export const slowCardOpen = () => !!cardHost('slow');

// openCapCard opens the lock's card with this label, unless a card is open
// already (it says what it said when opened).
export function openCapCard(label) {
    return !!label && openCard('cap', <CapCard label={label} onClose={closeCapCard} />);
}

export function closeCapCard() {
    closeCard('cap');
}

// openSlowCard opens the slow start's card, { verdict, html }, unless a card
// is open already.
export function openSlowCard(slow) {
    return !!slow && openCard('slow', <SlowCard verdict={slow.verdict} html={slow.html} onClose={closeSlowCard} />);
}

export function closeSlowCard() {
    closeCard('slow');
}

// onCards(fn): fn() on every open and close of either; returns the
// unsubscribe.
export function onCards(fn) {
    const h = () => fn();
    window.addEventListener(CARD_EVENT, h);
    return () => window.removeEventListener(CARD_EVENT, h);
}
