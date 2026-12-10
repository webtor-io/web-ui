// One registration per script: lib/asyncView.js keys the init on the
// script URL and ignores a second av() from the same file (see the note in
// app/resource/get.js). Compose one callback instead of calling this twice.
//
// The script's own address goes along: its element may have left the
// document before the script ran (its view rendered again while it was
// loading), and then it has no parent to read it from (lib/asyncView.js).
export default function (init, destroy = null) {
    const script = document.currentScript;
    window.av = window.av || [];
    window.av.push([script.parentElement, init, destroy, script.src]);
}