import { useRef, useEffect, useState, useMemo, useCallback } from 'preact/hooks';
import { rebindAsync } from '../../async';
import { initProgressLog } from '../../progressLog';
import { parseStreamName, extractInfoHash, extractFileIdx } from '../stream';
import { extractLanguages, supportsFlagEmoji } from '../lang';
import { loadPrefs, savePrefs } from '../prefs';
import { chipClass } from './discoverUtils';
import { ExpandableText } from './ExpandableText';
import { ReviewsList, useReviews } from './Reviews';
import { fetchCredits, peekCredits } from '../creditsClient';
import { SubscribeButton, OnAirDot } from './SubscribeButton';
import { isSeasonUnfinished } from '../seasonStatus';
import { getStreamPrefs, noneMatchPrefs, streamFields } from '../streamPrefs';
import { releaseText, releaseVideo } from '../release-video';
import { switchStates, switchCounts, hiddenBy, emptyStateKey, browserDecodesHevc, browserDecodesPq } from '../playback';
import { rememberRelease } from '../release-check';
import { StarIcon } from './StarIcon';
import { t, tf } from '../i18n';
import { genreLabels } from '../genres';

export function StreamModal({ modal, onClose, onEpisodeSelect, onStreamClick, onBackToEpisodes, onSeasonChange, hasCustomAddons, onSetupAddons, onRetryStreams, userStatuses, watchlistIds, onToggleWatched, onRate, onToggleWatchlist, onTabChange, subscriptionKeys, onToggleSubscription, hasSources, playback }) {
    const dialogRef = useRef(null);

    useEffect(() => {
        const dialog = dialogRef.current;
        if (!dialog) return;
        if (modal) {
            if (!dialog.open) dialog.showModal();
        } else {
            dialog.close();
        }
    }, [modal]);

    // Rebind async link handlers after Preact renders new <a data-async-target> elements
    useEffect(() => {
        if (modal && dialogRef.current) rebindAsync(dialogRef.current);
    }, [modal]);

    // Handle close via backdrop or Escape
    const handleClose = useCallback(() => {
        onClose();
    }, [onClose]);

    if (!modal) return null;

    return (
        <dialog ref={dialogRef} class="modal" onClose={handleClose}>
            <div class="modal-box bg-w-card border border-w-line/50 rounded-2xl max-w-2xl max-h-[calc(100dvh-2rem)] flex flex-col overflow-hidden p-0">
                <div class="flex justify-between items-center shrink-0 px-2 sm:px-6 pt-2 sm:pt-4 pb-1 sm:pb-2">
                    {onBackToEpisodes && (modal.view === 'streams' || modal.view === 'loading') ? (
                        <button
                            class="btn btn-sm btn-ghost text-w-muted hover:text-w-cyan gap-1 px-2"
                            onClick={onBackToEpisodes}
                        >
                            <svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                                <path d="M15 18l-6-6 6-6"/>
                            </svg>
                            {t('discover.episodes')}
                        </button>
                    ) : <div />}
                    <button
                        class="btn btn-sm btn-circle btn-ghost text-w-muted hover:text-base-content"
                        onClick={handleClose}
                    >
                        &#10005;
                    </button>
                </div>
                <div class="overflow-y-auto px-3 sm:px-6 pb-4 sm:pb-6">
                    <ModalBody modal={modal} onClose={handleClose} onEpisodeSelect={onEpisodeSelect} onStreamClick={onStreamClick} onSeasonChange={onSeasonChange} hasCustomAddons={hasCustomAddons} onSetupAddons={onSetupAddons} onRetryStreams={onRetryStreams} userStatuses={userStatuses} watchlistIds={watchlistIds} onToggleWatched={onToggleWatched} onRate={onRate} onToggleWatchlist={onToggleWatchlist} onTabChange={onTabChange} subscriptionKeys={subscriptionKeys} onToggleSubscription={onToggleSubscription} hasSources={hasSources} playback={playback} />
                </div>
            </div>
            <form method="dialog" class="modal-backdrop">
                <button tabindex="-1" aria-hidden="true">close</button>
            </form>
        </dialog>
    );
}

function ModalBody({ modal, onClose, onEpisodeSelect, onStreamClick, onSeasonChange, hasCustomAddons, onSetupAddons, onRetryStreams, userStatuses, watchlistIds, onToggleWatched, onRate, onToggleWatchlist, onTabChange, subscriptionKeys, onToggleSubscription, hasSources, playback }) {
    const videoId = modal.metaId || modal.itemId;
    const videoType = modal.itemType;
    const isImdb = videoId && videoId.startsWith('tt') && !videoId.includes(':');
    const status = isImdb && videoType && userStatuses ? userStatuses[videoId] : null;
    const inWatchlist = !!(isImdb && watchlistIds && watchlistIds.has && watchlistIds.has(videoId));
    const statusButtons = isImdb && videoType ? (
        <WatchedRateButtons
            videoId={videoId}
            videoType={videoType}
            watched={status?.watched || false}
            rating={status?.rating || 0}
            inWatchlist={inWatchlist}
            onToggleWatched={onToggleWatched}
            onRate={onRate}
            onToggleWatchlist={onToggleWatchlist}
        />
    ) : null;
    const headerMeta = {
        year: modal.year || modal.releaseInfo,
        imdbRating: modal.imdbRating,
        description: modal.description,
        // The episodes view holds the series' full meta, and an episode's
        // streams carry it in backToEpisodes: its genres stand in when the
        // card had none (a deep link, a watchlist card).
        genres: genreLabels(modal.genres?.length ? modal.genres : (modal.meta?.genres || modal.backToEpisodes?.meta?.genres), t).slice(0, 4),
        afterDescription: isImdb && videoType ? <Credits id={videoId} type={videoType} /> : null,
    };

    if (modal.view === 'loading') {
        return (
            <div>
                <ModalHeader title={modal.title} poster={modal.poster} subtitle={modal.subtitle} extra={statusButtons} {...headerMeta} />
                <p class="text-w-muted text-sm text-center py-6">{modal.subtitle || t('discover.loading')}</p>
            </div>
        );
    }

    if (modal.view === 'fetching') {
        return <FetchingView modal={modal} statusButtons={statusButtons} headerMeta={headerMeta} />;
    }

    if (modal.view === 'progress') {
        return <ProgressView logUrl={modal.logUrl} title={modal.title} poster={modal.poster} fileIdx={modal.fileIdx} />;
    }

    // Both settled views carry the same tab row — Episodes (N) / Reviews (M)
    // in the episodes view, Streams (N) / Reviews (M) + the video switches
    // in the streams view. Transient views (loading / fetching / progress) stay
    // reviews-free.
    const reviewsVideoId = isImdb && videoType ? videoId : null;

    if (modal.view === 'episodes') {
        return <EpisodePicker key={modal._seasonKey} modal={modal} onEpisodeSelect={onEpisodeSelect} defaultSeason={modal.defaultSeason} onSeasonChange={onSeasonChange} statusButtons={statusButtons} headerMeta={headerMeta} videoId={reviewsVideoId} videoType={videoType} onTabChange={onTabChange} subscriptionKeys={subscriptionKeys} onToggleSubscription={onToggleSubscription} hasSources={hasSources} />;
    }

    if (modal.view === 'streams') {
        return <StreamContent modal={modal} onStreamClick={onStreamClick} hasCustomAddons={hasCustomAddons} onSetupAddons={onSetupAddons} onRetryStreams={onRetryStreams} statusButtons={statusButtons} headerMeta={headerMeta} videoId={reviewsVideoId} videoType={videoType} onTabChange={onTabChange} subscriptionKeys={subscriptionKeys} onToggleSubscription={onToggleSubscription} hasSources={hasSources} playback={playback} />;
    }

    return null;
}

function WatchedRateButtons({ videoId, videoType, watched, rating, inWatchlist, onToggleWatched, onRate, onToggleWatchlist }) {
    const handleWatched = useCallback((e) => {
        e.stopPropagation();
        if (onToggleWatched) onToggleWatched({ id: videoId, type: videoType });
    }, [videoId, videoType, onToggleWatched]);

    const handleRate = useCallback((e) => {
        e.stopPropagation();
        if (onRate) onRate({ id: videoId, type: videoType });
    }, [videoId, videoType, onRate]);

    const handleWatchlist = useCallback((e) => {
        e.stopPropagation();
        if (onToggleWatchlist) onToggleWatchlist({ id: videoId, type: videoType });
    }, [videoId, videoType, onToggleWatchlist]);

    // Mobile bumps the join group to btn-sm + larger icons for comfortable
    // touch targets (~36px tall, close to the 44px iOS guideline given the
    // inner icon's hit-box). Desktop stays btn-xs to keep the modal header
    // dense alongside the title and metadata.
    return (
        <div class="join mt-2 mb-1">
            {watched ? (
                <button type="button" onClick={handleWatched}
                    class="btn btn-ghost btn-sm sm:btn-xs join-item border border-green-500/20 text-green-400 hover:bg-green-500/10 whitespace-nowrap"
                    title={t('discover.unmarkWatched')}
                    aria-label={t('discover.unmarkWatched')}>
                    <svg class="w-5 h-5 sm:w-4 sm:h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>
                    <span class="hidden sm:inline">{t('discover.watched')}</span>
                </button>
            ) : (
                <button type="button" onClick={handleWatched}
                    class="btn btn-ghost btn-sm sm:btn-xs join-item border border-w-line text-w-sub hover:border-green-500/40 hover:text-green-400 whitespace-nowrap"
                    title={t('discover.markWatched')}
                    aria-label={t('discover.markWatched')}>
                    <svg class="w-5 h-5 sm:w-4 sm:h-4" fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor">
                        <path stroke-linecap="round" stroke-linejoin="round" d="M2.036 12.322a1.012 1.012 0 0 1 0-.639C3.423 7.51 7.36 4.5 12 4.5c4.638 0 8.573 3.007 9.963 7.178.07.207.07.431 0 .639C20.577 16.49 16.64 19.5 12 19.5c-4.638 0-8.573-3.007-9.963-7.178Z" />
                        <path stroke-linecap="round" stroke-linejoin="round" d="M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z" />
                    </svg>
                    <span class="hidden sm:inline">{t('discover.watched')}</span>
                </button>
            )}
            {rating > 0 ? (
                <button type="button" onClick={handleRate}
                    class="btn btn-ghost btn-sm sm:btn-xs join-item border border-yellow-500/20 text-yellow-400 hover:bg-yellow-500/10 whitespace-nowrap"
                    title={t('discover.changeRating')}
                    aria-label={t('discover.changeRating')}>
                    <StarIcon class="w-5 h-5 sm:w-4 sm:h-4" />
                    {rating}
                </button>
            ) : (
                <button type="button" onClick={handleRate}
                    class="btn btn-ghost btn-sm sm:btn-xs join-item border border-w-line text-w-sub hover:border-yellow-500/40 hover:text-yellow-400 whitespace-nowrap"
                    title={t('discover.rate')}
                    aria-label={t('discover.rate')}>
                    <svg class="w-5 h-5 sm:w-4 sm:h-4" fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor">
                        <path stroke-linecap="round" stroke-linejoin="round" d="M11.48 3.499a.562.562 0 0 1 1.04 0l2.125 5.111a.563.563 0 0 0 .475.345l5.518.442c.499.04.701.663.321.988l-4.204 3.602a.563.563 0 0 0-.182.557l1.285 5.385a.562.562 0 0 1-.84.61l-4.725-2.885a.562.562 0 0 0-.586 0L6.982 20.54a.562.562 0 0 1-.84-.61l1.285-5.386a.562.562 0 0 0-.182-.557l-4.204-3.602a.562.562 0 0 1 .321-.988l5.518-.442a.563.563 0 0 0 .475-.345L11.48 3.5Z" />
                    </svg>
                    <span class="hidden sm:inline">{t('discover.rate')}</span>
                </button>
            )}
            {onToggleWatchlist && (
                inWatchlist ? (
                    <button type="button" onClick={handleWatchlist}
                        class="btn btn-ghost btn-sm sm:btn-xs join-item border border-w-pink/30 text-w-pinkL hover:bg-w-pink/10 hover:border-w-pink/40 whitespace-nowrap"
                        title={t('discover.removeFromWatchlist')}
                        aria-label={t('discover.removeFromWatchlist')}>
                        <svg class="w-5 h-5 sm:w-4 sm:h-4" viewBox="0 0 24 24" fill="currentColor"><path d="M11.645 20.91l-.007-.003-.022-.012a15.247 15.247 0 0 1-.383-.218 25.18 25.18 0 0 1-4.244-3.17C4.688 15.36 2.25 12.174 2.25 8.25 2.25 5.322 4.714 3 7.688 3A5.5 5.5 0 0 1 12 5.052 5.5 5.5 0 0 1 16.313 3c2.973 0 5.437 2.322 5.437 5.25 0 3.925-2.438 7.111-4.739 9.256a25.175 25.175 0 0 1-4.244 3.17 15.247 15.247 0 0 1-.383.219l-.022.012-.007.004-.003.001a.752.752 0 0 1-.704 0l-.003-.001Z"/></svg>
                        <span class="hidden sm:inline">{t('discover.watchlist.label')}</span>
                    </button>
                ) : (
                    <button type="button" onClick={handleWatchlist}
                        class="btn btn-ghost btn-sm sm:btn-xs join-item border border-w-line text-w-sub hover:border-w-pink/40 hover:text-w-pinkL whitespace-nowrap"
                        title={t('discover.addToWatchlist')}
                        aria-label={t('discover.addToWatchlist')}>
                        <svg class="w-5 h-5 sm:w-4 sm:h-4" fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round">
                            <path d="M21 8.25c0-2.485-2.099-4.5-4.688-4.5-1.935 0-3.597 1.126-4.312 2.733-.715-1.607-2.377-2.733-4.313-2.733C5.1 3.75 3 5.765 3 8.25c0 7.22 9 12 9 12s9-4.78 9-12Z" />
                        </svg>
                        <span class="hidden sm:inline">{t('discover.watchlist.label')}</span>
                    </button>
                )
            )}
        </div>
    );
}

const CREDIT_LINES = [
    ['directors', 'discover.credits.director'],
    ['creators', 'discover.credits.creator'],
];

// Directors / creators as lines, the cast as a line that opens a photo strip,
// all from TMDB under the description. Draws nothing until the answer
// arrives, and nothing for an empty one. The answer is kept with its id, so
// a switch of title never shows the previous title's names.
function Credits({ id, type }) {
    const [loaded, setLoaded] = useState(null);
    useEffect(() => {
        let live = true;
        fetchCredits(id, type).then(c => { if (live) setLoaded({ id, c }); });
        return () => { live = false; };
    }, [id, type]);
    const credits = loaded?.id === id ? loaded.c : peekCredits(id);
    const lines = CREDIT_LINES.filter(([field]) => credits?.[field]?.length);
    const cast = credits?.people || [];
    if (!lines.length && !cast.length) return null;
    return (
        <div class="text-sm text-w-sub leading-relaxed mt-1 space-y-1">
            {lines.map(([field, key]) => (
                <p key={field} class="line-clamp-2"><span class="text-w-muted">{t(key)}:</span> {credits[field].join(', ')}</p>
            ))}
            {cast.length > 0 && <CastStrip id={id} cast={cast} />}
        </div>
    );
}

// Titles whose strip the viewer opened. The header remounts on every view
// switch (fetching → streams), and the strip must not fold up under them.
const openCast = new Set();

// The first four names, two lines at most; the strip of photos opens in
// place (owner, 2026-10-23). Not rendered while closed, so no photo is fetched before.
function CastStrip({ id, cast }) {
    const [open, setOpen] = useState(() => openCast.has(id));
    const onToggle = e => {
        const now = e.currentTarget.open;
        if (now) openCast.add(id); else openCast.delete(id);
        setOpen(now);
    };
    return (
        <details class="group" open={open} onToggle={onToggle}>
            <summary class="flex items-end gap-1 cursor-pointer list-none [&::-webkit-details-marker]:hidden">
                <span class="min-w-0 line-clamp-2">
                    <span class="text-w-muted">{t('discover.credits.cast')}:</span>{' '}
                    <span class="group-open:hidden">{cast.slice(0, 4).map(m => m.name).join(', ')}</span>
                </span>
                <span class="shrink-0 text-w-cyan transition-transform group-open:rotate-90" aria-hidden="true">▸</span>
            </summary>
            {open && (
                <div class="flex gap-3 overflow-x-auto pt-4 pb-1 px-2 -mx-2">
                    {cast.map(m => <CastPhoto key={m.name} member={m} />)}
                </div>
            )}
        </details>
    );
}

// A proxied photo (/lib/person/photo) over a placeholder that shows when
// there is none or it fails to load.
function CastPhoto({ member }) {
    const [failed, setFailed] = useState(false);
    return (
        <div class="w-20 shrink-0 text-center">
            <div class="relative w-18 h-27 mx-auto rounded-lg overflow-hidden transition-transform duration-200 origin-bottom hover:scale-115 bg-gradient-to-br from-w-purple/20 via-w-pink/10 to-w-cyan/15 text-w-purpleL/60 grid place-items-center">
                <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" class="w-9 h-9" aria-hidden="true"><path fill-rule="evenodd" d="M7.5 6a4.5 4.5 0 1 1 9 0 4.5 4.5 0 0 1-9 0ZM3.751 20.105a8.25 8.25 0 0 1 16.498 0 .75.75 0 0 1-.437.695A18.683 18.683 0 0 1 12 22.5c-2.786 0-5.433-.608-7.812-1.7a.75.75 0 0 1-.437-.695Z" clip-rule="evenodd" /></svg>
                {member.photo && !failed && (
                    <img src={member.photo} alt="" loading="lazy" class="absolute inset-0 w-full h-full object-cover" onError={() => setFailed(true)} />
                )}
            </div>
            <div class="mt-1 text-xs leading-tight line-clamp-2">{member.name}</div>
        </div>
    );
}

function ModalHeader({ title, poster, subtitle, extra, afterDescription, year, imdbRating, genres, description }) {
    const [imgError, setImgError] = useState(false);

    return (
        <div class="flex gap-3 sm:gap-5 mb-4">
            <div class="shrink-0 w-[100px] sm:w-[140px] aspect-[2/3] rounded-xl overflow-hidden border border-w-line/30 shadow-lg relative">
                <div class="absolute inset-0 bg-gradient-to-br from-w-purple/20 via-w-pink/10 to-w-cyan/15 text-w-purpleL/60 flex items-center justify-center">
                    <div class="text-center font-bold text-sm p-3 line-clamp-3 drop-shadow-sm">
                        {title || t('discover.unknown')}
                    </div>
                </div>
                {poster && !imgError && (
                    <img
                        src={poster}
                        alt={title || ''}
                        class="absolute inset-0 w-full h-full object-cover"
                        onError={() => setImgError(true)}
                    />
                )}
            </div>
            <div class="flex flex-col justify-center min-w-0">
                <h3 class="font-bold text-lg line-clamp-2">{title || t('discover.unknown')}</h3>
                {(year || imdbRating || genres?.length > 0) && (
                    <div class="flex flex-wrap items-center gap-2 mt-1 text-sm text-w-sub">
                        {year && <span>{year}</span>}
                        {imdbRating && (
                            <span class="flex items-center gap-1 text-yellow-400">
                                <StarIcon class="w-3.5 h-3.5" />
                                {parseFloat(imdbRating).toFixed(1)}
                            </span>
                        )}
                        {genres?.length > 0 && <span>{genres.join(', ')}</span>}
                    </div>
                )}
                {extra}
                {description && <ExpandableText text={description} lines={3} textClass="text-sm text-w-sub leading-relaxed" class="mt-1" />}
                {afterDescription}
                {subtitle && <p class="text-sm text-w-muted mt-1">{subtitle}</p>}
            </div>
        </div>
    );
}

// --- Progress View ---

function ProgressView({ logUrl, title, poster, fileIdx }) {
    const containerRef = useRef(null);

    useEffect(() => {
        if (!logUrl || !containerRef.current) return;
        const host = containerRef.current.querySelector('.progress-alert');
        if (!host) return;

        const sdk = initProgressLog(host);
        return () => sdk.destroy();
    }, [logUrl]);

    return (
        <div>
            <ModalHeader title={title} poster={poster} subtitle={t('discover.preparingResource')} />
            <div ref={containerRef}>
                {logUrl ? (
                    // Same host shape as partials/load/progress.html: a div (cards
                    // emitted by the job carry their own forms) inside #log-load,
                    // so the dead-magnet card's retry re-renders the log here
                    // instead of navigating "main" away from the modal. Inside,
                    // what partials/job_log.html renders.
                    <div id="log-load" data-async-layout={'{{ template "load/progress" $ }}'}>
                        <div class="progress-alert" data-async-progress-log={logUrl} data-async-target="main">
                            {fileIdx != null && <input type="hidden" name="file-idx" value={fileIdx} />}
                            <div class="job-stage" hidden>
                                <div class="job-stage-row">
                                    <span class="loading loading-spinner loading-sm job-stage-spin" aria-hidden="true"></span>
                                    <span class="job-stage-title"></span>
                                    <span class="job-stage-meta"></span>
                                </div>
                                <progress class="progress job-stage-bar" max="100"></progress>
                            </div>
                            <div class="job-results"></div>
                            <details class="job-steps">
                                <summary>{t('discover.showSteps')}</summary>
                                <div class="log-target"></div>
                            </details>
                            <p class="sr-only" role="status" data-job-announce></p>
                        </div>
                    </div>
                ) : (
                    <div class="text-center py-4">
                        <span class="loading loading-spinner loading-md text-w-cyan"></span>
                    </div>
                )}
            </div>
        </div>
    );
}

// --- Fetching View (per-addon progress) ---

function FetchingView({ modal, statusButtons, headerMeta }) {
    const { title, poster, addons } = modal;

    // No "fetching streams (N/M)" subtitle — the per-addon rows below carry
    // the same progress with more detail.
    return (
        <div>
            <ModalHeader title={title} poster={poster} extra={statusButtons} {...headerMeta} />
            <div class="flex flex-col gap-2 py-2">
                {addons.map((addon, i) => (
                    <div key={i} class="flex items-center gap-3 px-3 py-2 rounded-lg border border-w-line/50">
                        {addon.status === 'fetching' && (
                            <span class="loading loading-spinner loading-xs text-w-cyan flex-shrink-0"></span>
                        )}
                        {addon.status === 'done' && (
                            <svg class="w-4 h-4 text-green-500 flex-shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5">
                                <path d="M20 6L9 17l-5-5"/>
                            </svg>
                        )}
                        {addon.status === 'error' && (
                            <svg class="w-4 h-4 text-red-400 flex-shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5">
                                <path d="M18 6L6 18M6 6l12 12"/>
                            </svg>
                        )}
                        <span class={`text-sm truncate ${addon.status === 'error' ? 'text-red-400' : addon.status === 'done' ? 'text-w-sub' : 'text-w-text'}`}>
                            {addon.status === 'fetching' && tf('discover.fetchingAddon', addon.host)}
                            {addon.status === 'done' && tf('discover.addonStreams', addon.host, addon.count)}
                            {addon.status === 'error' && tf('discover.errorFetchingAddon', addon.host)}
                        </span>
                    </div>
                ))}
            </div>
        </div>
    );
}

// --- Modal tabs (shared by episodes & streams views) ---

// ModalTabs — the Primary (N) / Reviews (M) chip row. `extra` lands
// right-aligned (the video switches in the streams view). The reviews chip is
// disabled until reviews arrive and stays disabled at zero.
function ModalTabs({ tab, onSwitch, primaryLabel, reviews, showReviews, extra }) {
    return (
        <div class="flex items-center gap-1.5 mb-3 flex-wrap">
            <button type="button" class={chipClass(tab === 'primary')} onClick={() => onSwitch('primary')}>
                {primaryLabel}
            </button>
            {showReviews && (
                <button
                    type="button"
                    class={chipClass(tab === 'reviews')}
                    disabled={!reviews || reviews.length === 0}
                    onClick={() => onSwitch('reviews')}
                >
                    {tf('discover.tabReviews', reviews === null ? '…' : reviews.length)}
                </button>
            )}
            {extra && <div class="ml-auto">{extra}</div>}
        </div>
    );
}

function ReviewsTabContent({ reviews }) {
    if (reviews === null) {
        return <div class="text-center py-6"><span class="loading loading-spinner loading-md text-w-cyan"></span></div>;
    }
    return <ReviewsList reviews={reviews} />;
}

// --- Stream Content ---

function is4kStream(parsedInfo) {
    return parsedInfo.labels.some(l => l === '4K');
}

// What Discover knows about playback here before anyone asked: nothing
// (lib/discover/playback.js). A modal rendered without DiscoverApp's
// context behaves as one whose checks have not answered -- the list as it
// has always been, no promises either way.
const UNANSWERED = { caps: 'unknown', decodes: null, part: false, declared: null };

// The three switches: what the viewer's choice is stored under, and the
// name of its Umami events. The 4K ones keep the names they have always
// had, and no fields, so their series goes on.
const SWITCHES = {
    hevc: { pref: 'showHevc', event: 'discover-hevc' },
    hdr: { pref: 'showHdr', event: 'discover-hdr' },
    uhd: { pref: 'show4k', event: 'discover-4k' },
};

const answerOf = (v) => (v === true ? 'yes' : v === false ? 'no' : 'unknown');

function StreamContent({ modal, onStreamClick, hasCustomAddons, onSetupAddons, onRetryStreams, statusButtons, headerMeta, videoId, videoType, onTabChange, subscriptionKeys, onToggleSubscription, hasSources, playback }) {
    const { title, poster, streams, error, failedAddons } = modal;
    const failed = failedAddons || [];
    // Tab state lives in the modal (synced to the ?tab= URL param by
    // DiscoverApp) so browser back/forward walks streams ⇄ reviews.
    const tab = modal.tab === 'reviews' ? 'reviews' : 'primary';
    const reviews = useReviews(videoId, videoType);
    const switchTab = useCallback((next) => {
        if (next !== tab && onTabChange) onTabChange(next);
    }, [tab, onTabChange]);
    const [retrying, setRetrying] = useState(false);
    const handleRetry = useCallback(async (e) => {
        e?.stopPropagation?.();
        if (retrying || !onRetryStreams) return;
        setRetrying(true);
        try { await onRetryStreams(); } finally { setRetrying(false); }
    }, [onRetryStreams, retrying]);

    // The viewer's own choices, as stored: a boolean only where they flipped
    // the switch. Everything else is a default (lib/discover/playback.js).
    const [choices, setChoices] = useState(() => {
        const prefs = loadPrefs();
        return { showHevc: prefs.showHevc, showHdr: prefs.showHdr, show4k: prefs.show4k };
    });
    const [warningFor, setWarningFor] = useState(null);
    const ctx = playback || UNANSWERED;
    const states = useMemo(() => switchStates({ ...ctx, prefs: choices }), [ctx, choices]);

    const parsed = useMemo(() => streams.map(s => parseStreamName(s.name)), [streams]);

    const streamLangs = useMemo(() =>
        streams.map(s => extractLanguages(s.title || '').map(l => l.name)),
        [streams]
    );

    // What each release's name says about its video, and whether it is 4K
    // (the 4K chip, as before).
    const rows = useMemo(() => streams.map((s, i) => ({
        video: releaseVideo(releaseText(s)),
        uhd: is4kStream(parsed[i]),
    })), [streams, parsed]);

    // How many releases each switch is about, before any filtering (the 4K
    // switch's depends on whether 4K plays here).
    const counts = useMemo(() => switchCounts(rows, states), [rows, states]);

    // Base streams: the ones no switch hides.
    const { baseStreams, baseParsed, baseLangs, baseRows } = useMemo(() => {
        const indices = [];
        for (let i = 0; i < rows.length; i++) {
            if (hiddenBy(rows[i], states).length === 0) indices.push(i);
        }
        return {
            baseStreams: indices.map(i => streams[i]),
            baseParsed: indices.map(i => parsed[i]),
            baseLangs: indices.map(i => streamLangs[i]),
            baseRows: indices.map(i => rows[i]),
        };
    }, [streams, parsed, streamLangs, rows, states]);

    // Every release is hidden by a switch: say which, rather than show an
    // empty list.
    const emptyKey = useMemo(() => emptyStateKey(rows, states), [rows, states]);

    // Once per list (a new list is a new `streams`; flipping a switch is
    // not): how the names read and how much the switches hide as they
    // stand -- the measure of the defaults (docs/discover.md).
    useEffect(() => {
        if (!streams.length) return;
        try {
            window.umami?.track('discover-streams-classified', {
                n: rows.length,
                hevc: counts.hevc,
                hdr: counts.hdr,
                uhd: rows.filter(r => r.uhd).length,
                dv5: rows.filter(r => r.video.dv5).length,
                unknown_codec: rows.filter(r => r.video.codec === 'unknown').length,
                hidden: rows.length - baseStreams.length,
                empty: baseStreams.length === 0,
                dec_hevc: answerOf(browserDecodesHevc(ctx.decodes)),
                dec_pq: answerOf(browserDecodesPq(ctx.decodes)),
                caps: ctx.caps,
                uhd_plays: states.uhd.plays,
            });
        } catch (e) {
            // A count that cannot be sent is not a reason to break the list.
        }
    }, [streams]);

    const { allSources, allLabels, allLangs } = useMemo(() => {
        const sources = [];
        const labels = [];
        const seenLabelsLower = {};
        for (let i = 0; i < baseParsed.length; i++) {
            const info = baseParsed[i];
            // A source that only ever returned torrents another source also
            // had would otherwise have no chip at all: dedup keeps one row,
            // and that row is labelled with the winning source. Reading the
            // chips as "what my sources found" requires the losers too.
            for (const src of sourcesOf(baseStreams[i], info)) {
                if (!sources.includes(src)) sources.push(src);
            }
            for (const lbl of info.labels) {
                const lower = lbl.toLowerCase();
                if (!seenLabelsLower[lower]) {
                    seenLabelsLower[lower] = true;
                    labels.push(lbl);
                }
            }
        }
        const langs = [];
        const seenLangs = {};
        for (const s of baseStreams) {
            for (const lang of extractLanguages(s.title || '')) {
                if (!seenLangs[lang.name]) {
                    seenLangs[lang.name] = true;
                    langs.push(lang);
                }
            }
        }
        return { allSources: sources, allLabels: labels, allLangs: langs };
    }, [baseParsed, baseStreams]);

    const [activeSources, setActiveSources] = useState(() => {
        const prefs = loadPrefs();
        if (!prefs.sources) return {};
        const result = {};
        for (const src of prefs.sources) {
            if (allSources.includes(src)) result[src] = true;
        }
        return result;
    });

    const [activeLabels, setActiveLabels] = useState(() => {
        const prefs = loadPrefs();
        if (!prefs.labels) return {};
        const result = {};
        for (const lbl of prefs.labels) {
            if (allLabels.some(l => l.toLowerCase() === lbl.toLowerCase())) result[lbl] = true;
        }
        return result;
    });

    const [activeLang, setActiveLang] = useState(() => {
        const prefs = loadPrefs();
        if (!prefs.lang) return null;
        return allLangs.some(l => l.name === prefs.lang) ? prefs.lang : null;
    });

    const hasFilters = allSources.length > 1 || allLabels.length > 0 || allLangs.length > 1;

    const filteredStreams = useMemo(() => {
        const activeSrcKeys = Object.keys(activeSources);
        const activeLblKeys = Object.keys(activeLabels);
        if (!activeSrcKeys.length && !activeLblKeys.length && !activeLang) {
            return baseStreams.map((s, i) => ({ stream: s, parsed: baseParsed[i], video: baseRows[i].video, langs: baseLangs[i], visible: true }));
        }
        return baseStreams.map((s, i) => {
            let show = true;
            if (activeSrcKeys.length > 0 && !sourcesOf(s, baseParsed[i]).some(src => activeSources[src])) show = false;
            if (show && activeLblKeys.length > 0) {
                const lblLower = baseParsed[i].labels.map(l => l.toLowerCase());
                if (!activeLblKeys.every(k => lblLower.includes(k.toLowerCase()))) show = false;
            }
            if (show && activeLang && !baseLangs[i].includes(activeLang)) show = false;
            return { stream: s, parsed: baseParsed[i], video: baseRows[i].video, langs: baseLangs[i], visible: show };
        });
    }, [baseStreams, baseParsed, baseLangs, baseRows, activeSources, activeLabels, activeLang]);

    const visibleCount = filteredStreams.filter(s => s.visible).length;
    const hasActiveFilters = Object.keys(activeSources).length > 0 || Object.keys(activeLabels).length > 0 || activeLang;

    // trackSwitch: the switch's Umami event. HEVC and HDR say what the
    // browser answered; the 4K events stay as they were.
    const trackSwitch = useCallback((kind, what) => {
        const name = `${SWITCHES[kind].event}-${what}`;
        if (kind === 'uhd') window.umami?.track(name);
        else {
            const decoded = kind === 'hevc' ? browserDecodesHevc(ctx.decodes) : browserDecodesPq(ctx.decodes);
            window.umami?.track(name, { browser: answerOf(decoded) });
        }
    }, [ctx]);

    const choose = useCallback((kind, on) => {
        const pref = SWITCHES[kind].pref;
        setChoices(prev => ({ ...prev, [pref]: on }));
        savePrefs({ [pref]: on });
    }, []);

    // Turning a switch off is always quiet. Turning one on warns where the
    // releases it shows will not play well here: 4K always (its switch only
    // holds 4K that does not play here), HEVC and HDR only where the browser
    // answered that it does not decode them.
    const toggleSwitch = useCallback((kind) => {
        if (states[kind].shown) {
            choose(kind, false);
            trackSwitch(kind, 'disabled');
            return;
        }
        if (kind === 'uhd' || states[kind].warns) {
            setWarningFor(kind);
            trackSwitch(kind, 'toggle-attempt');
            return;
        }
        choose(kind, true);
        trackSwitch(kind, 'enabled');
    }, [states, choose, trackSwitch]);

    const confirmSwitch = useCallback(() => {
        if (!warningFor) return;
        choose(warningFor, true);
        trackSwitch(warningFor, 'enabled');
        setWarningFor(null);
    }, [warningFor, choose, trackSwitch]);

    const cancelSwitch = useCallback(() => {
        if (!warningFor) return;
        trackSwitch(warningFor, 'cancelled');
        setWarningFor(null);
    }, [warningFor, trackSwitch]);

    const toggleSource = useCallback((src) => {
        setActiveSources(prev => {
            const next = { ...prev };
            if (next[src]) delete next[src];
            else next[src] = true;
            savePrefs({ sources: Object.keys(next) });
            return next;
        });
    }, []);

    const toggleLabel = useCallback((lbl) => {
        setActiveLabels(prev => {
            const next = { ...prev };
            if (next[lbl]) delete next[lbl];
            else next[lbl] = true;
            savePrefs({ labels: Object.keys(next) });
            return next;
        });
    }, []);

    const toggleLang = useCallback((langName) => {
        setActiveLang(prev => {
            const next = prev === langName ? null : langName;
            savePrefs({ lang: next });
            return next;
        });
    }, []);

    // The subscribe offer both empty states end with. A user with no
    // sources configured is offered nothing here: the poller searches the
    // addons and indexers they set up, so a subscription would be a promise
    // we cannot keep. That case already has its own "set up addons" prompt.
    // Nothing in the list is what this account asked for. Discover shows
    // every stream on purpose, so this is a note above the list, not a
    // filter: the streams stay, and the offer to be told about a better one
    // sits next to the explanation.
    const prefsMiss = useMemo(
        () => noneMatchPrefs(parsed, streams.map(streamFields), getStreamPrefs()),
        [parsed, streams],
    );

    const subscribeCTA = (note, source) => {
        if (!modal.subTarget || !hasSources) return null;
        return (
            <div class="mt-5 pt-4 border-t border-w-line/60 text-center">
                <p class="text-sm text-w-sub mb-3">{note}</p>
                <SubscribeButton
                    target={{ ...modal.subTarget, source }}
                    subscriptionKeys={subscriptionKeys}
                    onToggle={onToggleSubscription}
                />
            </div>
        );
    };

    // Streams-tab content. Empty states render inside the tab so the
    // Streams/Reviews row stays visible — a title with zero streams can
    // still have readable reviews.
    let streamsContent;
    if (streams.length === 0 && failed.length > 0) {
        // When the empty result is caused (or partly caused) by addon
        // failures, surface that explicitly instead of the generic
        // "no streams" copy. Without this the user can't tell whether
        // the title genuinely has no streams or their Torrentio is down.
        const onlyFailure = failed[0];
        const headline = failed.length === 1
            ? onlyFailure.notice || tf('discover.streamsFailedOne', onlyFailure.name || onlyFailure.host)
            : tf('discover.streamsFailedMany', failed.length);
        streamsContent = (
            <div class="text-center py-4">
                <svg class="w-12 h-12 text-yellow-400/50 mx-auto mb-3" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.4">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126ZM12 15.75h.007v.008H12v-.008Z"/>
                </svg>
                <p class="text-sm text-w-text mb-1">{headline}</p>
                {!(failed.length === 1 && onlyFailure.notice) && <p class="text-xs text-w-muted mb-4">{t('discover.streamsFailedBody')}</p>}
                {failed.length > 1 && (
                    <ul class="text-xs text-w-sub mb-4 inline-block text-left">
                        {failed.map(f => (
                            <li key={f.host}>· {f.name || f.host}</li>
                        ))}
                    </ul>
                )}
                <div class="flex justify-center gap-2">
                    <button
                        class="btn btn-soft-cyan btn-sm"
                        onClick={handleRetry}
                        disabled={retrying}
                    >
                        {retrying && <span class="loading loading-spinner loading-xs"></span>}
                        {t('discover.retry')}
                    </button>
                </div>
            </div>
        );
    } else if (streams.length === 0) {
        streamsContent = (
            <div class="text-center py-6">
                <p class="text-w-muted text-sm">
                    {error || t('discover.noStreams')}
                </p>
                {!hasCustomAddons && (
                    <>
                        <p class="text-w-sub text-xs mt-2 mb-4">
                            {t('discover.installAddonsHint')}
                        </p>
                        <button
                            class="btn btn-ghost btn-sm border border-w-line hover:border-w-cyan/30 hover:text-w-cyan"
                            onClick={onSetupAddons}
                        >
                            {t('discover.setupAddonsBtn')}
                        </button>
                    </>
                )}
                {subscribeCTA(t('discover.subscriptions.emptyText'), 'empty_streams')}
            </div>
        );
    } else {
        streamsContent = (
            <>
            {failed.length > 0 && (
                <div class="mb-3 flex items-center gap-2 px-3 py-2 rounded-lg border border-yellow-500/30 bg-yellow-500/5">
                    <svg class="w-4 h-4 text-yellow-400 flex-shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                        <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126ZM12 15.75h.007v.008H12v-.008Z"/>
                    </svg>
                    <span class="text-xs text-yellow-100/85 flex-1 min-w-0">
                        {failed.length === 1
                            ? failed[0].notice || tf('discover.streamsPartialFailureOne', failed[0].name || failed[0].host)
                            : tf('discover.streamsPartialFailureMany', failed.length)}
                    </span>
                    <button
                        class="btn btn-ghost btn-xs text-yellow-100/85 hover:bg-yellow-500/10 hover:text-yellow-100 flex-shrink-0"
                        onClick={handleRetry}
                        disabled={retrying}
                    >
                        {retrying && <span class="loading loading-spinner loading-xs"></span>}
                        {t('discover.retry')}
                    </button>
                </div>
            )}

            {prefsMiss && modal.subTarget && hasSources && (
                <div class="mb-3 px-3 py-3 rounded-lg border border-w-line/60 bg-w-surface/40 text-center">
                    <p class="text-sm text-w-sub mb-2">{t('discover.subscriptions.prefsMiss')}</p>
                    <SubscribeButton
                        target={{ ...modal.subTarget, source: 'prefs_miss' }}
                        subscriptionKeys={subscriptionKeys}
                        onToggle={onToggleSubscription}
                        size="xs"
                    />
                </div>
            )}

            {hasFilters && (
                <FilterChips
                    allSources={allSources}
                    allLabels={allLabels}
                    allLangs={allLangs}
                    activeSources={activeSources}
                    activeLabels={activeLabels}
                    activeLang={activeLang}
                    onToggleSource={toggleSource}
                    onToggleLabel={toggleLabel}
                    onToggleLang={toggleLang}
                />
            )}

            {emptyKey ? (
                <p class="text-w-muted text-sm text-center py-6">
                    {tf(emptyKey, rows.length)}
                </p>
            ) : (
                <>
                    <div class="flex flex-col gap-2 max-h-[400px] overflow-y-auto">
                        {filteredStreams.map(({ stream, parsed: info, video, visible }, i) => (
                            visible && <StreamRow key={i} stream={stream} info={info} video={video} onStreamClick={onStreamClick} />
                        ))}
                    </div>

                    {hasActiveFilters && visibleCount === 0 && (
                        <div class="py-6">
                            <p class="text-w-muted text-sm text-center">{t('discover.noFilterMatch')}</p>
                            {subscribeCTA(t('discover.subscriptions.emptyText'), 'empty_filters')}
                        </div>
                    )}
                </>
            )}
            </>
        );
    }

    // No stream-count subtitle — the count already lives in the
    // "Streams (N)" tab chip. Only the addon-failure headline remains.
    const headerSubtitle = streams.length === 0 && failed.length > 0
        ? t('discover.streamsFailedTitle')
        : undefined;

    return (
        <div>
            <ModalHeader title={title} poster={poster} subtitle={headerSubtitle} extra={statusButtons} {...headerMeta} />

            <ModalTabs
                tab={tab}
                onSwitch={switchTab}
                primaryLabel={tf('discover.tabStreams', baseStreams.length)}
                reviews={reviews}
                showReviews={!!videoId}
                extra={tab === 'primary' ? (
                    <VideoSwitches states={states} counts={counts} warningFor={warningFor}
                        onToggle={toggleSwitch} onConfirm={confirmSwitch} onCancel={cancelSwitch} />
                ) : null}
            />

            {tab === 'reviews' ? <ReviewsTabContent reviews={reviews} /> : streamsContent}
        </div>
    );
}

// The texts of each switch: its label, and the warning shown before it
// turns on. The 4K warning's body depends on why 4K does not play here
// (playback.js uhdWarningKey).
function switchTexts(kind, states) {
    if (kind === 'hevc') {
        return { label: t('discover.hevc'), title: t('discover.warningHevcTitle'), body: t('discover.warningHevcBody'), confirm: t('discover.showHevc') };
    }
    if (kind === 'hdr') {
        return { label: t('discover.hdr'), title: t('discover.warningHdrTitle'), body: t('discover.warningHdrBody'), confirm: t('discover.showHdr') };
    }
    return { label: t('discover.include4k'), title: t('discover.warning4kTitle'), body: t(states.uhd.warningKey), confirm: t('discover.show4k') };
}

// VideoSwitches: HEVC, HDR and 4K, each only where the list has releases
// it is about -- for 4K, releases that will not play here. The warning
// hangs under the whole row, so it stays inside the modal whichever
// switch asked for it and however the row wraps on a phone.
function VideoSwitches({ states, counts, warningFor, onToggle, onConfirm, onCancel }) {
    const shown = [];
    if (counts.hevc > 0) shown.push('hevc');
    if (counts.hdr > 0) shown.push('hdr');
    if (counts.uhd > 0) shown.push('uhd');
    if (!shown.length) return null;
    const warning = warningFor ? switchTexts(warningFor, states) : null;
    return (
        <div class="relative flex items-center justify-end gap-x-3 gap-y-1 flex-wrap">
            {shown.map(kind => (
                <label key={kind} class="flex items-center gap-1.5 cursor-pointer select-none" data-switch={kind}>
                    <input
                        type="checkbox"
                        checked={states[kind].shown}
                        onChange={() => onToggle(kind)}
                        class="toggle toggle-xs toggle-soft"
                    />
                    <span class="text-xs text-w-sub">
                        {switchTexts(kind, states).label}
                        <span class="text-w-muted ml-0.5">({counts[kind]})</span>
                    </span>
                </label>
            ))}

            {warning && (
                <div class="absolute right-0 top-full mt-1.5 z-dropdown bg-w-card border border-w-line rounded-xl shadow-lg p-3 w-64" data-switch-warning={warningFor}>
                    <p class="text-[10px] font-semibold text-w-text uppercase tracking-wide">{warning.title}</p>
                    <p class="text-[11px] text-w-muted mt-0.5 leading-snug">
                        {warning.body}
                    </p>
                    <div class="flex justify-between gap-1.5 mt-2">
                        <button
                            class="btn btn-ghost btn-xs text-w-muted"
                            onClick={onCancel}
                        >
                            {t('discover.cancel')}
                        </button>
                        <button
                            class="btn btn-xs btn-ghost border border-red-400/30 text-red-400/70 hover:bg-red-400/10 hover:text-red-400"
                            onClick={onConfirm}
                        >
                            {warning.confirm}
                        </button>
                    </div>
                </div>
            )}
        </div>
    );
}

// sourcesOf lists every source that returned a stream: the one whose copy
// survived dedup, plus the ones recorded on it (see dedupeStreamsByHash).
function sourcesOf(stream, info) {
    const out = [info.source];
    for (const name of (stream?.alsoFrom || [])) {
        if (!out.includes(name)) out.push(name);
    }
    return out;
}

function FilterChips({ allSources, allLabels, allLangs, activeSources, activeLabels, activeLang, onToggleSource, onToggleLabel, onToggleLang }) {
    // Windows renders flag emoji as bare letter pairs ("RU") — drop the
    // flag there and let the language name carry the chip.
    const showFlags = supportsFlagEmoji();
    return (
        <div class="flex flex-wrap gap-1.5 mb-3">
            {allSources.map(src => (
                <button
                    key={`src-${src}`}
                    class={chipClass(activeSources[src], 'xs')}
                    onClick={() => onToggleSource(src)}
                >
                    {src}
                </button>
            ))}
            {allLabels.map(lbl => (
                <button
                    key={`lbl-${lbl}`}
                    class={chipClass(activeLabels[lbl], 'xs')}
                    onClick={() => onToggleLabel(lbl)}
                >
                    {lbl}
                </button>
            ))}
            {allLangs.map(lang => (
                <button
                    key={`lang-${lang.name}`}
                    class={chipClass(activeLang === lang.name, 'xs')}
                    onClick={() => onToggleLang(lang.name)}
                >
                    {showFlags ? `${lang.flag} ${lang.name}` : lang.name}
                </button>
            ))}
        </div>
    );
}

// The mark of a stream Webtor already holds. Filled where the quality chips
// are tinted: it is the one chip that says something about the wait, not about
// the release.
const CACHED_CHIP_ICON = (
    <svg class="w-2.5 h-2.5" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
        <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"></polygon>
    </svg>
);

const PLAY_ICON = (
    <svg class="w-4 h-4 text-w-cyan" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
        <polygon points="5 3 19 12 5 21 5 3"></polygon>
    </svg>
);

function StreamRow({ stream, info, video, onStreamClick }) {
    const infoHash = extractInfoHash(stream);
    const fileIdx = extractFileIdx(stream);
    const titleLines = (stream.title || '').split('\n').filter(Boolean);

    const content = (
        <>
            <div class="flex-shrink-0 w-8 h-8 rounded-full bg-w-cyan/10 flex items-center justify-center">
                {PLAY_ICON}
            </div>
            <div class="min-w-0 flex-1">
                <div class="flex items-center gap-1.5 flex-wrap">
                    <span class="text-sm font-medium">{info.source}</span>
                    {info.labels.map(label => (
                        <span key={label} class="bg-w-cyan/10 text-w-cyan text-[10px] px-1.5 py-0.5 rounded font-medium">{label}</span>
                    ))}
                    {/* Dolby Vision profile 5 by name (release-video.js): no
                        HDR10 or SDR layer, so a browser shows it with wrong
                        colours on every route -- said for every browser, and
                        the row stays, since "Download" is one click on. Yellow,
                        as warnings are here; cyan describes the release. */}
                    {video && video.dv5 && (
                        <span class="border border-yellow-500/30 text-yellow-400/80 text-[10px] px-1.5 py-0.5 rounded font-medium" title={t('discover.badgeDv5Hint')} data-badge="dv5">{t('discover.badgeDv5')}</span>
                    )}
                    {/* Sources that returned the same torrent. Deduping to
                        one row keeps the list readable, but which of your
                        sources found a release is exactly what you look at
                        when checking whether an indexer works. */}
                    {(stream.alsoFrom || []).map(name => (
                        <span key={name} class="border border-w-line text-w-muted text-[10px] px-1.5 py-0.5 rounded font-medium" title={t('discover.alsoFrom')}>+ {name}</span>
                    ))}
                    {/* Last: the chips before it describe the release, this one is
                        an extra about the wait (owner, 2026-09-21). Being filled
                        is what makes it findable, not its place. */}
                    {stream.cached && (
                        <span class="bg-w-cyan text-w-bg text-[10px] px-1.5 py-0.5 rounded font-semibold inline-flex items-center gap-0.5" title={t('discover.cachedHint')}>
                            {CACHED_CHIP_ICON}{t('discover.cached')}
                        </span>
                    )}
                </div>
                {titleLines.map((line, i) => (
                    <div key={i} class="text-xs text-w-sub line-clamp-1">{line}</div>
                ))}
            </div>
            {!infoHash && (
                <span class="text-xs text-w-muted flex-shrink-0">{t('discover.noTorrent')}</span>
            )}
        </>
    );

    if (infoHash) {
        return (
            <div
                onClick={() => {
                    // What the name said, for the player to check against
                    // the file (release-check.js).
                    rememberRelease(window, infoHash, video, is4kStream(info));
                    onStreamClick(infoHash, fileIdx);
                }}
                class="cursor-pointer flex items-center gap-3 p-3 rounded-lg border border-w-line hover:border-w-cyan/30 hover:bg-w-surface/50 transition-all"
            >
                {content}
            </div>
        );
    }

    return (
        <div class="opacity-50 flex items-center gap-3 p-3 rounded-lg border border-w-line hover:border-w-cyan/30 hover:bg-w-surface/50 transition-all">
            {content}
        </div>
    );
}

// --- Episode Picker ---

function EpisodePicker({ modal, onEpisodeSelect, defaultSeason, onSeasonChange, statusButtons, headerMeta, videoId, videoType, onTabChange, subscriptionKeys, onToggleSubscription, hasSources }) {
    const { title, poster, meta } = modal;
    const videos = meta?.videos || [];
    // Same tab mechanics as StreamContent — Episodes (N) / Reviews (M),
    // synced to ?tab= through DiscoverApp for history navigation.
    const tab = modal.tab === 'reviews' ? 'reviews' : 'primary';
    const reviews = useReviews(videoId, videoType);
    const switchTab = useCallback((next) => {
        if (next !== tab && onTabChange) onTabChange(next);
    }, [tab, onTabChange]);

    const { seasons, seasonNums } = useMemo(() => {
        const s = {};
        for (const v of videos) {
            const sn = v.season != null ? v.season : 0;
            if (!s[sn]) s[sn] = [];
            s[sn].push(v);
        }
        const nums = Object.keys(s).map(Number).sort((a, b) => {
            if (a === 0) return 1;
            if (b === 0) return -1;
            return a - b;
        });
        return { seasons: s, seasonNums: nums };
    }, [videos]);

    const [activeSeason, setActiveSeason] = useState(() => {
        if (defaultSeason != null && seasonNums.includes(Number(defaultSeason))) {
            return Number(defaultSeason);
        }
        return seasonNums[0] ?? 0;
    });

    // Sync activeSeason when defaultSeason changes (e.g. popstate — component already mounted, useState initializer won't re-run)
    useEffect(() => {
        if (defaultSeason != null && seasonNums.includes(Number(defaultSeason))) {
            setActiveSeason(Number(defaultSeason));
        } else if (defaultSeason == null) {
            setActiveSeason(seasonNums[0] ?? 0);
        }
    }, [defaultSeason]);

    const episodes = useMemo(() =>
        (seasons[activeSeason] || []).slice().sort((a, b) => (a.episode || 0) - (b.episode || 0)),
        [seasons, activeSeason]
    );

    // Tab chip counts every episode across all seasons, specials
    // excluded — the seasons map buckets specials (and unknown-season
    // videos) under 0.
    const totalEpisodes = videos.length - (seasons[0]?.length || 0);

    // Which seasons are still running. The same rule the subscribe target
    // uses, computed once for the whole chip row.
    const airingSeasons = useMemo(() => {
        const out = new Set();
        for (const sn of seasonNums) {
            if (sn > 0 && isSeasonUnfinished(videos, sn, { status: meta?.status })) out.add(sn);
        }
        return out;
    }, [seasonNums, videos, meta]);

    // Subscribe target for the season currently in view. Null for specials,
    // for a finished season, and for anything whose id no external source
    // could resolve.
    const subTarget = useMemo(() => {
        const id = modal.itemId;
        if (!id || !id.startsWith('tt') || activeSeason <= 0) return null;
        if (!isSeasonUnfinished(videos, activeSeason, { status: meta?.status })) return null;
        return { kind: 'season', videoId: id, season: activeSeason, source: 'discover_season' };
    }, [modal.itemId, activeSeason, videos, meta]);

    if (!videos.length) {
        return (
            <div>
                <ModalHeader title={title} poster={poster} subtitle={t('discover.selectEpisode')} extra={statusButtons} {...headerMeta} />
                <p class="text-w-muted text-sm text-center py-6">{t('discover.noEpisodes')}</p>
            </div>
        );
    }

    return (
        <div>
            <ModalHeader title={title} poster={poster} subtitle={tab === 'primary' ? t('discover.selectEpisode') : undefined} extra={statusButtons} {...headerMeta} />

            <ModalTabs
                tab={tab}
                onSwitch={switchTab}
                primaryLabel={tf('discover.tabEpisodes', totalEpisodes)}
                reviews={reviews}
                showReviews={!!videoId}
            />

            {tab === 'reviews' ? <ReviewsTabContent reviews={reviews} /> : (
            <>
            <div class="flex items-center gap-2 mb-3">
                {seasonNums.length > 1 && (
                    <div class="flex gap-1.5 flex-wrap">
                        {seasonNums.map(sn => (
                            <button
                                key={sn}
                                class={chipClass(sn === activeSeason, 'xs')}
                                onClick={() => { setActiveSeason(sn); if (onSeasonChange) onSeasonChange(sn); }}
                            >
                                {/* A season that still has episodes coming
                                    says so on its own chip — it is why the
                                    bell next to it exists. The label and the
                                    dot share one flex line so the chip keeps
                                    its height and the label its centre. */}
                                <span class="inline-flex items-center gap-1.5 leading-none">
                                    {sn === 0 ? t('discover.specials') : `S${sn}`}
                                    {airingSeasons.has(sn) && <OnAirDot />}
                                </span>
                            </button>
                        ))}
                    </div>
                )}
                {seasonNums.length <= 1 && airingSeasons.has(activeSeason) && (
                    <span class="inline-flex items-center gap-1.5 text-xs text-w-cyan leading-none">
                        <OnAirDot />
                        {t('discover.subscriptions.onAir')}
                    </span>
                )}
                {/* The bell only appears on a season that still has episodes
                    coming — subscribing to a finished one would be a poll
                    that can never fire, and the server refuses it anyway.
                    hasSources gates it like the other two subscribe
                    affordances: the poller runs the user's own pipeline, so
                    an account with no sources gets no offer here either. */}
                {subTarget && hasSources && (
                    <div class="ml-auto shrink-0">
                        <SubscribeButton
                            target={subTarget}
                            subscriptionKeys={subscriptionKeys}
                            onToggle={onToggleSubscription}
                            size="xs"
                        />
                    </div>
                )}
            </div>

            <div class="max-h-[350px] overflow-y-auto">
                <div class="flex flex-col gap-1.5">
                    {episodes.map(episode => (
                        <button
                            key={episode.id || `${episode.season}-${episode.episode}`}
                            class="flex items-center gap-3 p-2.5 rounded-lg border border-w-line hover:border-w-cyan/30 hover:bg-w-surface/50 transition-all w-full text-left cursor-pointer bg-transparent"
                            onClick={() => onEpisodeSelect(episode, modal)}
                        >
                            <span class="flex-shrink-0 w-8 h-8 rounded-full bg-w-cyan/10 flex items-center justify-center text-xs font-bold text-w-cyan">
                                {episode.episode != null ? String(episode.episode) : '?'}
                            </span>
                            <div class="min-w-0 flex-1">
                                <div class="text-sm font-medium line-clamp-1">
                                    {episode.title || episode.name || tf('discover.episodeLabel', episode.episode || '?')}
                                </div>
                                {(episode.released || episode.overview) && (
                                    <div class="text-xs text-w-muted line-clamp-1">
                                        {episode.released
                                            ? new Date(episode.released).toLocaleDateString()
                                            : (episode.overview || '')}
                                    </div>
                                )}
                            </div>
                            <span class="text-w-muted flex-shrink-0">
                                <svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                                    <path d="M9 18l6-6-6-6"/>
                                </svg>
                            </span>
                        </button>
                    ))}
                </div>
            </div>
            </>
            )}
        </div>
    );
}
