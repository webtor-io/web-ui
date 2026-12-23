// Confetti for a finished step of the checklist: a burst from `from` (the toast,
// the strip after the first sign-in), up and towards the middle of the window.
// Only decoration: hidden from screen readers, takes no clicks, removes itself,
// and never runs for whoever asked for less motion.
const COLORS = ['#e84393', '#fd79a8', '#a29bfe', '#00cec9', '#ffeaa7'];
const PIECES = 70;
const LIFE = 2600; // the longest piece, with a margin

export default function celebrate(from) {
    if (!document.body.animate || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    const w = window.innerWidth;
    const h = window.innerHeight;
    // No box: the page is still hidden (app/layout.js), or nothing was passed.
    const r = from?.getBoundingClientRect();
    const x = r?.width ? r.left + r.width / 2 : w / 2;
    const y = r?.width ? r.top + r.height / 2 : h / 3;

    const box = document.createElement('div');
    box.className = 'confetti';
    box.setAttribute('aria-hidden', 'true');
    for (let i = 0; i < PIECES; i++) {
        const p = box.appendChild(document.createElement('i'));
        p.style.cssText = `left:${x}px;top:${y}px;height:${6 + Math.random() * 8}px;background:${COLORS[i % COLORS.length]}`;
        const dx = (w / 2 - x) * Math.random() * 0.8 + (Math.random() - 0.5) * Math.min(w, 700) * 0.8;
        const up = Math.min(y, h * 0.7) * (0.3 + Math.random() * 0.7);
        const turn = (Math.random() - 0.5) * 1440;
        p.animate([
            { transform: 'none', opacity: 1, easing: 'cubic-bezier(.1,.7,.4,1)' },
            { transform: `translate(${dx * 0.7}px, ${-up}px) rotate(${turn / 2}deg)`, opacity: 1, offset: 0.35, easing: 'ease-in' },
            { transform: `translate(${dx}px, ${h * 0.4 - up}px) rotate(${turn}deg)`, opacity: 0 },
        ], { duration: 1600 + Math.random() * 900, fill: 'both' });
    }
    document.body.appendChild(box);
    setTimeout(() => box.remove(), LIFE);
}
