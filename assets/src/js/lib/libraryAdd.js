// What the library button of the resource page says about its torrent
// (templates/partials/library/button.html). Two questions, not one and its
// opposite: a save that failed empties the button (lib/async.js puts almost
// any answer into its target), so "no add form" does not mean "saved".
// No imports here: every bundle that asks gets a copy.

// It may be saved. Not where the button is a sign-in link, nor on an upload of
// one's own, which is in the library from the start.
export function libraryAddOffered(doc) {
    return !!doc.querySelector('#library-button form[action$="/lib/add"]');
}

// It is in the library.
export function librarySaved(doc) {
    return !!doc.querySelector('#library-button form[action$="/lib/remove"]');
}

// The button may have been used since the server chose the step of a card:
// nothing is left to save, or the sign-in step's "Saved" is not true any more.
// Other steps do not depend on it.
export function stepOutdated(step, doc) {
    return (step === 'save' && !libraryAddOffered(doc)) || (step === 'sign-in' && libraryAddOffered(doc));
}
