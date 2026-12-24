import { useEffect, useRef } from 'preact/hooks';

// A menu that opens above a control and must not be cut by the player's frame
// (.wt-player is overflow:hidden; the audio player is one row tall). It is a
// `popover="manual"` element -- top layer, so neither overflow nor fullscreen
// clips it -- placed by hand from the button's rect: right edges aligned, above
// the button, pushed down just enough to stay on screen. Placed once: anything
// that moves the button (scroll, resize) closes it. Closes on a press outside
// and on Escape. Shared by the speed and the settings menus.
//
// A browser without the Popover API gets an in-flow menu (the `--open` class),
// clipped but usable; callers put the `popover` attribute on only when
// HAS_POPOVER, because the `[popover]` styles hide the element until
// :popover-open, which an older browser never reaches.
export const HAS_POPOVER = typeof HTMLElement !== 'undefined' && typeof HTMLElement.prototype.showPopover === 'function';

export function useAnchoredPopover(open, setOpen, rootRef, btnRef, menuRef) {
    useEffect(() => {
        if (!open) return undefined;
        const onDown = (e) => {
            if (rootRef.current && !rootRef.current.contains(e.target)) setOpen(false);
        };
        const onKey = (e) => { if (e.key === 'Escape') setOpen(false); };
        document.addEventListener('pointerdown', onDown, true);
        document.addEventListener('keydown', onKey);
        return () => {
            document.removeEventListener('pointerdown', onDown, true);
            document.removeEventListener('keydown', onKey);
        };
    }, [open]);

    useEffect(() => {
        const el = menuRef.current;
        if (!el || typeof el.showPopover !== 'function') return undefined;
        if (!open) {
            try { if (el.matches(':popover-open')) el.hidePopover(); } catch (e) { /* already closed */ }
            return undefined;
        }
        try { el.showPopover(); } catch (e) { /* already open */ }
        const b = btnRef.current.getBoundingClientRect();
        const m = el.getBoundingClientRect();
        const gap = 8;
        const top = Math.max(gap, b.top - gap - m.height);
        const left = Math.max(gap, Math.min(window.innerWidth - gap - m.width, b.right - m.width));
        el.style.top = `${Math.round(top)}px`;
        el.style.left = `${Math.round(left)}px`;
        const close = () => setOpen(false);
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [open]);
}

// useDockedPopover: a card docked to the bottom-right corner of the player,
// above the control bar. On a phone-width player the "up next" card is taller
// than the room above the controls, and inside the frame (overflow:hidden)
// its top was cut off (owner, 2026-09-20). Same cure as the menus: the top
// layer, placed by hand -- and kept inside the player all the same, which
// makes room for it (dockCard below).
//
// Unlike a menu it stays up while the page moves, so it follows a scroll and
// is re-placed on resize instead of closed. And it is re-SHOWN when fullscreen
// is entered: the top layer is ordered by arrival, so an element that goes
// fullscreen after the card came up would cover it.
const CONTROLS_CLEARANCE = 76; // the control bar, .wt-next-card's old `bottom`
const EDGE = 12;
const NAVBAR = 72; // the page's fixed navbar (style.css scroll-padding-top)
const INSET = 8; // the card under the player's top, where the top bar was
// ponytail: the big Play's half at its largest (player.css: min(5rem, 30cqh));
// under a 267 px player it is smaller, so a card within 40 px of the centre
// counts as over it a few px early.
const PLAY_HALF = 40;

// dockCard: where the card goes over a player of rect `box` (top, right,
// width, height) whose top bar is `bar` px tall, in a window `vw` wide, and
// what the player does for it. Docked by its bottom edge above the control
// bar, its right edge 12 px in, inside the window. Taller than the room
// between the top bar and the controls, it takes the bar's place (`tall`: the
// player draws no bar while it is up), and a player too short even then grows
// by what is missing (`minHeight`; 0 leaves it as it is). On a 320-390 px
// phone the card stuck 32-71 px out of the player's top, over the page's own
// Watch and Download (gallery, 2026-12-12).
//
// `overPlay`: the card covers the player's centre, where the big Play is
// drawn on a pause (the player then draws no big Play: the controls' own
// Play and the card's buttons stay). Under the card's glass it showed as a
// dark rim 3-8 px below the card on a 320-390 px phone, and on a 600 px
// desktop window the card covered two thirds of it (review, 2026-12-14).
// Taken from where the card is docked, not where the window's edge pushes
// it, so a scroll does not change it.
//
// `out`: the player is scrolled up under the navbar, all but its controls at
// most: the card is not drawn. Pushed down to the window's edge it stood over
// the navbar for the whole credits.
export function dockCard(box, card, bar, vw) {
    const tall = box.height - CONTROLS_CLEARANCE - bar < card.height;
    const need = Math.ceil(card.height + CONTROLS_CLEARANCE + INSET);
    const minHeight = tall && box.height < need ? need : 0;
    const height = Math.max(box.height, minHeight);
    const bottom = box.top + height;
    const left = Math.max(EDGE, Math.min(vw - EDGE - card.width, box.right - EDGE - card.width));
    const x = left - (box.right - box.width / 2); // the card's left edge from the centre
    const y = height / 2 - CONTROLS_CLEARANCE; // the card's bottom edge below the centre
    return {
        tall,
        minHeight,
        overPlay: x < PLAY_HALF && x + card.width > -PLAY_HALF && y > -PLAY_HALF && y - card.height < PLAY_HALF,
        out: bottom - CONTROLS_CLEARANCE <= NAVBAR,
        top: Math.max(EDGE, bottom - CONTROLS_CLEARANCE - card.height),
        left,
    };
}

// undock: the player as it is without the card -- no growth, its top bar
// and its big Play back. Whoever measures a player the card may be docked
// to undocks it first: the growth is the card's room, not the player's
// height (useDockedPopover below, replacePlayerOnStage).
export function undock(player) {
    player.style.minHeight = '';
    player.removeAttribute('data-docked-tall');
    player.removeAttribute('data-docked-over-play');
}

// `relayoutKey`: anything whose change alters the card's height (a line of
// text appearing). The card is docked by its BOTTOM edge, so it has to be
// placed again, or it would grow down over the controls.
export function useDockedPopover(visible, anchorEl, cardRef, relayoutKey = '') {
    const placeRef = useRef(null);
    useEffect(() => { if (placeRef.current) placeRef.current(); }, [relayoutKey]);
    useEffect(() => {
        const el = cardRef.current;
        if (!el || !anchorEl || typeof el.showPopover !== 'function') return undefined;
        if (!visible) {
            try { if (el.matches(':popover-open')) el.hidePopover(); } catch (e) { /* already closed */ }
            return undefined;
        }
        const put = (d) => {
            el.style.top = `${Math.round(d.top)}px`;
            el.style.left = `${Math.round(d.left)}px`;
            el.style.visibility = d.out ? 'hidden' : '';
        };
        // The player as it is without the card, every time: its own growth
        // is not room.
        const place = () => {
            undock(anchorEl);
            const bar = anchorEl.querySelector('.wt-player-top-overlay');
            const d = dockCard(anchorEl.getBoundingClientRect(), el.getBoundingClientRect(), bar ? bar.offsetHeight : 0, window.innerWidth);
            if (d.tall) anchorEl.setAttribute('data-docked-tall', '');
            if (d.overPlay) anchorEl.setAttribute('data-docked-over-play', '');
            if (d.minHeight) anchorEl.style.minHeight = `${d.minHeight}px`;
            put(d);
        };
        // A scroll moves the player, not the room the card needs: the card
        // follows the player as it is (grown already, so the bar does not
        // count), and the player is left alone. Undocked and grown again on
        // every scroll event, it cost two forced layouts each, and near the
        // page's end a document 41-80 px shorter for a moment could pull the
        // scroll position up (review, 2026-12-13).
        const follow = () => put(dockCard(anchorEl.getBoundingClientRect(), el.getBoundingClientRect(), 0, window.innerWidth));
        placeRef.current = place;
        const show = () => {
            try { if (el.matches(':popover-open')) el.hidePopover(); } catch (e) { /* not open */ }
            try { el.showPopover(); } catch (e) { /* already open */ }
            place();
        };
        // The player moved into a page rendered anew (next-item-go.js syncPage,
        // loadAsyncView.js keepJobs): a popover taken out of the document
        // closes. Both say 'async' with the player back in it.
        const again = () => { if (el.isConnected && !el.matches(':popover-open')) show(); };
        show();
        window.addEventListener('async', again);
        window.addEventListener('scroll', follow, true);
        window.addEventListener('resize', place);
        // On the way out the card is in the top layer already: shown again, it
        // would lie over a dialog opened meanwhile.
        const onFullscreen = () => (document.fullscreenElement || document.webkitFullscreenElement ? show() : place());
        document.addEventListener('fullscreenchange', onFullscreen);
        document.addEventListener('webkitfullscreenchange', onFullscreen);
        return () => {
            window.removeEventListener('async', again);
            window.removeEventListener('scroll', follow, true);
            window.removeEventListener('resize', place);
            document.removeEventListener('fullscreenchange', onFullscreen);
            document.removeEventListener('webkitfullscreenchange', onFullscreen);
            placeRef.current = null;
            undock(anchorEl);
            try { if (el.matches(':popover-open')) el.hidePopover(); } catch (e) { /* gone */ }
        };
    }, [visible, anchorEl]);
}
