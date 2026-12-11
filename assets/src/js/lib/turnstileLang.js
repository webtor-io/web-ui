// The language of a Turnstile widget: the page's (<html lang>), in the codes
// Turnstile's `language` option takes. Left to itself ('auto') it follows the
// browser, so a Russian page in an English browser asked for its click in
// English (demo audit, 2026-12). Every language of the site is on
// Turnstile's list; two need their region there: the site's zh is
// Simplified Chinese and its pt Brazilian Portuguese (docs/i18n.md).
// Anything else stays 'auto': a code Turnstile does not know could fail the
// widget, and with it every anonymous job start.
const CODES = {
    en: 'en', ru: 'ru', es: 'es', de: 'de', fr: 'fr', pt: 'pt-br',
    it: 'it', pl: 'pl', tr: 'tr', nl: 'nl', cs: 'cs', zh: 'zh-cn',
};

export function turnstileLanguage(lang = document.documentElement.lang) {
    const base = String(lang || '').toLowerCase().split('-')[0];
    return Object.prototype.hasOwnProperty.call(CODES, base) ? CODES[base] : 'auto';
}
