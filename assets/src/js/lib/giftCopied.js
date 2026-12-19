// The Friends Pass copy button after a copy (partials/profile/gift.html,
// app/profile/gift.js), as in the mockup: cyan, the check instead of the copy
// icon (the template ships both, the check hidden), and "Copied" from
// data-copied-text. Only the label's span is rewritten: textContent on the
// button would drop the icons.
export function markCopied(btn) {
    const [copyIcon, check] = btn.querySelectorAll('svg');
    copyIcon?.classList.add('hidden');
    check?.classList.remove('hidden');
    btn.classList.replace('btn-soft', 'btn-soft-cyan');
    (btn.querySelector('span') || btn).textContent = btn.dataset.copiedText;
}

// Every [data-gift-copy] under root copies its address on a click, then reads
// "Copied" and calls onCopied — the giver block and a giver's own link on
// /gift (views/gift/get.html). Without navigator.clipboard, or when the copy
// is refused, nothing changes: the page shows the address some other way.
export function wireCopies(root, onCopied) {
    for (const btn of root.querySelectorAll('[data-gift-copy]')) {
        btn.addEventListener('click', async () => {
            try {
                // No clipboard (an insecure page) throws here too.
                await navigator.clipboard.writeText(btn.dataset.giftCopy);
            } catch (e) {
                return;
            }
            markCopied(btn);
            onCopied?.();
        });
    }
}
