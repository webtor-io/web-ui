package parsetorrentname

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// adultStudioRe is a compiled anchored form of adultStudioAlternation,
// used by the Website→Studio promotion fixup in Parse.
var adultStudioRe = regexp.MustCompile(`(?i)^(?:` + adultStudioAlternation + `)$`)

// qualityTransformer canonicalises Quality field values. The regex
// alternation matches many surface forms ("WEB-DL", "WEBDL",
// "WEB-DLRip", "BluRay", "BLURAY", "DvDScr", "telesync", ...); the
// stored value is the canonical token from this table so downstream
// consumers don't branch on case/punctuation variants.
//
// Keys are case-folded by MapTransformer at construction time; write
// them lowercase here for readability. Values are the canonical form.
//
// "PPV"-prefixed broadcast forms ("PPV.HDTV", "PPV WEB-DL") fold
// down to the base source — wrestling/sports PPV is a delivery
// channel, not a quality tier. The Sport flag (FieldTypeSport)
// already carries the broadcast context.
// codecTransformer canonicalises Codec field values to lowercase
// tokens regardless of source casing. h.264/H264/AVC all describe
// the same codec — store "x264". HEVC/H265 → "x265". The explicit
// "X264"/"XViD"/"xvid" entries exist so MapTransformer's case-fold
// lookup turns mixed-case source forms into the canonical lowercase
// values (entries with the same key:value are kept for documentation).
var codecTransformer = NewMapTransformer(map[string]string{
	"avc":   "x264",
	"h264":  "x264",
	"h.264": "x264",
	"hevc":  "x265",
	"h265":  "x265",
	"h.265": "x265",
	"x264":  "x264",
	"x265":  "x265",
	"xvid":  "xvid",
	"divx":  "divx",
	"av1":   "av1",
})

var qualityTransformer = NewMapTransformer(map[string]string{
	// Disc-based rips
	"bd":     "BluRay",
	"bluray": "BluRay",
	"bdrip":  "BDRip",
	"brrip":  "BRRip",
	"dvdrip": "DVDRip",
	"dvdscr": "DVDScr",

	// Internet/streaming sources
	"web-dl":    "WEB-DL",
	"webdl":     "WEB-DL",
	"web-dlrip": "WEB-DLRip",
	"webdlrip":  "WEB-DLRip",
	"webrip":    "WEBRip",
	"wbbrip":    "WEBRip",
	"hdrip":     "HDRip",

	// Off-air capture (PPV-prefix forms now go through FieldTypePPV)
	"hdtv": "HDTV",
	"pdtv": "PDTV",

	// Other physical sources
	"satrip": "SATRip",
	"tvrip":  "TVRip",
	"camrip": "CamRip",

	// Cam / telesync (in-theatre recordings)
	"cam":      "CAM",
	"hdcam":    "HDCAM",
	"ts":       "TS",
	"hdts":     "HDTS",
	"hd-ts":    "HDTS",
	"telesync": "TS",
})

// Release-quality keywords, split into two groups so the Episode
// `.NN.<Quality>` anchor (Russian DVDRip pack convention) can opt into
// the SAFE subset while the Quality field-parser keeps the full list.
//
// qualityRipForms — encode-from-source labels (DVDRip, BluRay, WEB-DL,
// SATRip, etc.). These never appear after an event/sport id in real
// torrent names, so they're safe to anchor episode digits against.
//
// qualityBroadcastForms — broadcast/cam labels (HDTV, PPV.HDTV, CAM,
// TS, Telesync). PPV events ("UFC.179.PPV.HDTV") put the event id
// right before these markers, so anchoring `.NN.<broadcast>` would
// false-fire episode=179 — broadcast forms are deliberately excluded
// from the episode anchor.
//
// qualityAlternation is the union, used by the Quality field-parser.
// Always referenced inside `(?i)\b(...)\b` or `(?i)(?:...)` to keep
// case-insensitivity + word boundaries explicit at each call site.
const (
	// `PPV` prefix is intentionally dropped from these alternations —
	// it's its own field now (FieldTypePPV) so Quality keeps a clean
	// source-tier value. See ppvMatcher below.
	qualityRipForms       = `DVDRip|DVDRIP|BluRay|B[DR]Rip|WEB-?DL(?:Rip)?|HDRip|W[EB]BRip|CamRip|DvDScr|SATRip|TVRip`
	qualityBroadcastForms = `[HP]DTV|(?:HD)?CAM|(?:HD-?)?TS|telesync`
	qualityAlternation    = qualityRipForms + `|` + qualityBroadcastForms

	// adultStudioAlternation — curated adult-studio / cam-site names
	// from ai_enrich.query telemetry. Shared by adultMatcher (transient
	// flag) and the FieldTypeStudio parser (extracts the name into
	// Studio so the title parser doesn't keep the prefix). Add new
	// names here in lowercase; the `(?i)` modifier handles mixed-case.
	//
	// Multi-word brands embed `\.?` between tokens so both the dotted
	// form ("Facial.Abuse") and the concatenated form ("FacialAbuse")
	// match — the parser doesn't strip dots before field matching.
	//
	// Weekly skiplist mining 2026-09-07: `brazzers(?:exxtra)?` — the
	// sub-label form "brazzersexxtra.26.09.01.name" failed the trailing
	// `\b` of the bare entry; `myfriendshotmom` (10 rows, always
	// "<site>.<first>.<last>"); and the candidates that repeated for
	// three weeks with 0 FP: `hidden[\s.-]?zone`, `n?sxyprn`,
	// `sorefordays`, `nyap2p`.
	//
	// 2026-12-23, from a week of unflagged torrents: the last six and
	// `private gold|specials`. The last three have no form with a space:
	// "New Sensations in Sound" and "Young Adult Time Travel" are not adult.
	adultStudioAlternation = `blackedraw|blacked|brazzers(?:exxtra)?|naughtyamerica|mylf|milfy|mylfx|milfty|hegre|onlyfans|only[\s.-]+fans|manyvids|pornstarwife|wowgirls|spankmonster|momswapped|momswap|familyswap|sislovesme|daughterswap|dadcrush|dontfuckmydaughter|mydadshotgirlfriend|mommys?[\s.-]?girl|latinpapixxl|latinpapi|allover30|gilfaf|edgedandbound|maturenl|mofos|ersties|hgshequ|hhd800|fakehub|bangbros|realitykings|teamskeet|atkgalleria|atkhairy|czechcasting|fc2[\s.-]?ppv|heyzo|10musume|1pondo|s-cute|stickam|voyeur-russian|julesjordan(?:video)?|jules[\s.-]jordan[\s.-]?video|nubilesporn|exploitedcollegegirls|kink\.com|milflicious|wankzvr|tushy|deeper\.com|vixen\.com|vixen\s*-\s*[a-z]+|strippers4k|rkprime|backroomcastingcouch|angelslove|beautyangels|cockyboys|facial[\s.-]?abuse|ghetto[\s.-]?gaggers|pure[\s.-]?taboo|enature|family[\s.-]?therapy(?:[\s.-]?xxx)?|slr\s+originals|slroriginals|color[\s.-]?climax|1by[\s.-]?day|tamedteens|legalporno|lethal[\s.-]?hardcore|mtcang|madoubt|argentinacasting|defloration|hookuphotshot|vrlatina|pornolab|blacksonblondes|sexuallybroken|faketaxi|adorable[\s.-]?teens|missax|naturistin|xxxviciosaszt|prime[\s.-]?revolution|stripchat|fansly\.com|sandra[\s.-]?flame|youngperps|momcomesfirst|mollyredwolf|tonightsgirlfriend|migoto[\s.-]?vr|eporner\.com|evil[\s.-]?angel|virtual[\s.-]?taboo|kinkvr|slr[\s_-]+vr[a-z]+|bonkge|cameel|sexandsubmission|hardcoregangbang|cuckoldsessions|transroommates|fuckingmachines|publicdisgrace|dungeonsex|electrosluts|whippedass|girlsdoporn|teensexmania|slim4k|trans500|wakeupnfuck|wunf|crushcuties|thisvid\.com|pornovrai|cockhero|cock[\s.-]?hero|nextdoor[\s.-]?mature|xvideosred|oopsfamily|slim[\s.-]?vr|metart|narcos[\s.-]?gx|treasure[\s.-]?island[\s.-]?media|intimatepov|rickysroom|loveherfeet|showstars|badoinkvr|baikal[\s.-]?films|elitepain|graias|raging[\s.-]?stallion|sexmex|trickymasseur|woodmancastingx?|pornpros|castingcouch[\s.-]?hd|swallowed|swallowsalon|mommyandme|vrconk|czechvr|realjamvr|darkroomvr|tmwvrnet|vrcosplayx|vrhush|dancingbear|hijab[\s.-]?hookups|please-cuck[\s.-]?me|please-fuck[\s.-]?my[\s.-]?wife|familytherapyxxx|naturist[\s.-]?freedom|gangland[\s.-]?cream[\s.-]?pie|faphouse|fap[\s.-]?house|corbin[\s.-]?fisher|fantia|fansly|analvids|nympho|vrspy|carib(?:beancom)?|clips4sale|private[\s.-]?(?:media|society|gold|specials)|roccosiffredi|cospuri|wifey\.com|familiestied|kinkclassics|cmnm|jm[\s.-]?productions|perverted[\s.-]?stories|marc[\s.-]?dorcel|dorcel|allblackx|brasileirinhas|milfvr|netvideogirls|publicbang|amateurallure|alisonprod|sleazy[\s.-]?germany|pervtherapy|filthypov|inkasex|sweetsinner|czech[\s.-]?(?:massage|streets|casting|wife|home|experiment|garden|gangbang|fantasy|sauna|spy|taxi|hunter|orgasm|parties|pool|snooper|supermodels|switch|twins)|myfriendshotmom|hidden[\s.-]?zone|n?sxyprn|sorefordays|nyap2p|21[\s.-]?sextury|elegant[\s.-]?angel|reality[\s.-]?junkies|devils\.?film|newsensations|adult\.?time|` +
		adultSiteAlternation

	// adultSiteAlternation -- names from two open directories of adult sites
	// (the scrapers of the Stash community and Wikidata) seen on torrents the
	// parser had not flagged, checked one by one (2026-12-23). The directories
	// themselves are no list to match: they hold "hunter", "deeper" and
	// "youtube". Not added: performers' names, which other people bear too, and
	// names that ordinary files bear (a site called like a game's "RawAttack").
	// First the names matched in several words too; then, as one word only,
	// those that ordinary titles contain or that were seen in no other form.
	adultSiteAlternation = "" +
		`asian[\s.-]?sex[\s.-]?diary|bareback[\s.-]?that[\s.-]?hole|belami[\s.-]?online` +
		`|black[\s.-]?tgirls|blue[\s.-]?coyote[\s.-]?pictures|caballero[\s.-]?home[\s.-]?video` +
		`|college[\s.-]?boy[\s.-]?physicals|dirty[\s.-]?auditions|erotic[\s.-]?planet` +
		`|freeuse[\s.-]?fantasy|gender[\s.-]?x[\s.-]?films|house[\s.-]?of[\s.-]?gord` +
		`|jacquie[\s.-]?et[\s.-]?michel[\s.-]?elite|mom[\s.-]?wants[\s.-]?to[\s.-]?breed` +
		`|my[\s.-]?pervy[\s.-]?family|nuru[\s.-]?massage|oldje[\s.-]?3some|pegas[\s.-]?productions` +
		`|pinko[\s.-]?tgirls|pkf[\s.-]?studios|sketchy[\s.-]?sex|taboo[\s.-]?heat` +
		`|transex[\s.-]?domination|xvideos[\s.-]?com` +
		`|50plusmilfs|amourangels|assteenmouth|bbcsurprise|bearfilms|becomingfemme|bondagecafe` +
		`|boyshalfwayhouse|brattysis|bravofucker|brokestraightboys|caribbeancompr|carnalplus` +
		`|cherrypimps|circlejerkboys|cocksuremen|cuckhunter|cumlouder|deepinsex|desperateamateurs` +
		`|diabolicvideo|dorcelclub|evilerotic|exploitedteens|fakehostel|familydick` +
		`|femmeproductions|freeusemilf|fuckedhard18|girlsgotcream|girlsoutwest|gloryholeswallow` +
		`|gloryquest|gotfilled|guysinsweatpants|hijabhookup|hotmilfsfuck|hungyoungbrit|ifeelmyself` +
		`|immorallive|interracialpass|kin8tengoku|ladyboygold|ladyboysfuckedbareback|ladyboyvice` +
		`|lanewgirl|lethalhardcorevr|letstryanal|littleasians|lucasentertainment|maketeengape` +
		`|menareslaves|milehighmedia|mommysboy|mongerinasia|mplstudios|mrluckylife` +
		`|mybabysittersclub|newhalfclub|nextdoorbuddies|nextdoororiginals|nubilefilms` +
		`|nylonspunkjunkies|ohmyholes|oldgoesyoung|oldnyoung|passionhd|pervertedpov|petitehdporn` +
		`|porncornvr|pornfidelity|pornmegaload|pridestudios|propertysex|puremature|raunchybastards` +
		`|realtimebondage|reflectivedesire|sneakysex|studiofow|swallowbay|sweetfemdom` +
		`|sweetheartvideo|teachmyass|teenfidelity|theflourishxxx|touchmywife|transcest|trikepatrol` +
		`|twotgirls|ultrafilms|virtualrealpassion|wearehairy|whiteteensblackcocks|wickedpictures`

	// kindAlternation — anime release-segment tags. Shared by the Kind
	// field-parser (captures the tag word) and the Episode anchor that
	// extracts the digit trailing the tag ("<show> - ONA 01"). Same
	// reuse pattern as qualityAlternation.
	kindAlternation = `ONA|OVA|OAD|NCOP|NCED`

	// ordinalAlternation — the spelled ordinals of "Second Season".
	// ordinalTransformer turns them into the season number.
	ordinalAlternation = `first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth`
	// seasonWordAlternation — "season" in the other languages the corpora
	// name season folders in, Russian before this list. Counted on the
	// five replay corpora (2026-12-21), files under such a word: kausi
	// 1,600 (one 1,328-file linked pack read no season at all), sezon
	// 398, temporada 165, stagione 97, staffel 77, saison 25, säsong 21.
	seasonWordAlternation = `сезон|kausi|sezon|temporada|stagione|staffel|saison|säsong`
	// episodeWordAfterNumberAlternation — the episode words numbered in
	// front: "5 серия", "(01.seriya)", "18. Bölüm", "01 выпуск",
	// "01.ser". On the replay corpora (2026-12-21) file names carry them
	// 73 (серия), 83 (seriya), 63 (выпуск), 40 (ser) and 9 (bölüm) times.
	episodeWordAfterNumberAlternation = `серия|seriya|bölüm|выпуск|ser`

	// javPrefixAlternation — JAV studio-code prefixes for the
	// "<prefix><sep><3-5 digit serial>" release convention. Curated
	// from ai_enrich.query telemetry and grouped by studio so it's
	// obvious where a new prefix belongs (and which group's other
	// codes might also be missing). Group order has no effect on
	// regex behavior — RE2 alternation has no observable left-to-right
	// preference here, every branch has the same shape and is followed
	// by the same anchor (`[\s\-_.]*\d{2,5}…`). Used by adultMatcher
	// below.
	//
	// Pruned from this list intentionally: `md`, `roe`, `shc`, `sw`,
	// `jul`, `mum`, `stars` — 2-4 char prefixes that collide too
	// easily with legitimate content ("MD-80" airliner, "Roe v Wade",
	// "stars 2024"). Acceptable FN cost; see 2026-05-13 audit notes.
	javPrefixAlternation = "" +
		// S1 NO.1 STYLE (Japan's largest JAV label, incl. ONEZ debut series)
		`ssis|ssni|snis|snos|sone|start|onez` +
		// MOODYZ
		`|miaa|miab|mibb|mide|midv|mikr|mimk|mird|mism|mdhr` +
		// IdeaPocket (IP, incl. IPVR)
		`|ipx|ipz|ipzz|ipvr` +
		// Madonna / JU-* family
		`|juq|jufd|jufe|juvr|juy|jur` +
		// Attackers
		`|atid|rbd|shkd|adn` +
		// Premium
		`|pred|prtd` +
		// PRESTIGE
		`|aarm|abf|abp|abw|gvh` +
		// Faleno
		`|fsdss|fns` +
		// kawaii* (CAWD), K-M Produce (MKMP, KTRA)
		`|cawd|ktra|mkmp` +
		// SOD Create (incl. SOD VR — SAVR / SVACE)
		`|sdab|sdde|sdmu|savr|svace` +
		// Honnaka / Hunters
		`|hnd|hbad|hmn|huntc` +
		// Das! / DASS / DLDSS family
		`|daa|dasd|dass|dldss|dnjr` +
		// Wanz Factory (WAAA replaces WANZ post-2021)
		`|wanz|waaa` +
		// VENUS
		`|venu|venx` +
		// K-M Group cells (KBD / KBPD)
		`|kbd|kbpd` +
		// MGS digital labels
		`|mgnl|mngs` +
		// Single-label entries (one prefix per studio)
		`|ebod|dvaj|maxvr|dpvr|nhdtb|real|rki|apns|niks|mmus|meyd` +
		// Other JAV codes — studio attribution unknown / less common.
		// Move into a named group above once attribution is confirmed.
		`|beaf|gmem|imoe|jera|lafbd|pfes|tyhpj|mudr|getchu|rct` +
		// Added 2026-06-15 from weekly skiplist TP-mining: mida (×12
		// unflagged adult, re-recommended 3 weeks), pppe/ngod/rctd
		// (distinct 4-char JAV codes; rctd ≠ existing rct — the `\d`
		// serial requirement means "rct" never matches the "rctd" form).
		`|mida|pppe|ngod|rctd` +
		// Added 2026-08-10 from weekly skiplist TP-mining (CARRY 03.08 + NEW).
		// NOT added: `stars` ("Dallas Stars 28"), `jul` ("Video Jul 01") —
		// see prune note above; STARS handled as hyphenated form in adultMatcher.
		`|buena|imbd|mvsd|ebwh|lcdv|nsps|3dsvr` +
		`|royd|siro|orec|husr|fjin|cawb|ymdd|marr|kmeg|mdx|gone|oyc|natr|dandy` +
		`|tsds|cosh|sivr|miqd`
)

var yearMatcher = func() *RegexpMatcher {
	m := NewRegexpMatcherLast(
		`\b((19\d{2}|20\d{2})\s*[-–—]\s*(?:19\d{2}|20\d{2}))\b`,
		`\b(((?:19[0-9]|20[0-9])[0-9]))\b`,
	)
	m.skip = yearToCome
	return m
}()

// now is the clock, for the tests to set.
var now = time.Now

// yearToCome reports whether s is a year no release can have yet, later than
// the next one: it is a number in a title ("Gullhaven 2049"), a site
// ("2048.cc") or a clock time.
func yearToCome(s string) bool {
	y, err := strconv.Atoi(s)
	return err == nil && y > now().Year()+1
}

var fieldParsers = FieldParsers{
	{FieldTypeExtended, NewRegexpMatcher(`(?i)\b((EXTENDED(?:.CUT)?))\b`), nil},
	{FieldTypeHardcoded, NewRegexpMatcher(`(?i)\b((HC))\b`), nil},
	{FieldTypeProper, NewRegexpMatcher(`(?i)\b((PROPER))\b`), nil},
	{FieldTypeRepack, NewRegexpMatcher(`(?i)\b((REPACK))\b`), nil},
	{FieldTypeWidescreen, NewRegexpMatcher(`(?i)\b((WS))\b`), nil},
	{FieldTypeUnrated, NewRegexpMatcher(`(?i)\b((UNRATED))\b`), nil},
	{FieldType3D, NewRegexpMatcher(`(?i)\b((3D))\b`), nil},
	{FieldTypeAVC, NewRegexpMatcher(`(?i)\b((AVC))\b`), nil},
	{FieldTypeDubbing, NewRegexpMatcher(`(?i)\b(([ADM]?VO|DUB))\b`), nil},
	{FieldTypeSplitScenes, NewRegexpMatcher(`(?i)\b((SPLIT.?SCENES))\b`), nil},
	// Preview-clip marker. Real release torrents commonly bundle a 30-60s
	// "sample" preview file (e.g. "Movie.2015.sample.mkv", "1 Min Sample.mkv",
	// "Movie (Sample).mkv"). Downstream enricher drops these from the
	// movies/series list when the same torrent carries a non-sample file —
	// otherwise a single torrent produces two movies (the real film and the
	// preview), each calling AI/TMDB independently.
	{FieldTypeSample, NewRegexpMatcher(`(?i)\b((sample))\b`), nil},
	// FieldTypeAdult lives outside the fieldParsers slice — see
	// adultMatcher below. Detected via TransientFieldParser so the
	// matched keyword is reported (Adult=true) but its span is NOT
	// consumed, otherwise "Bang My Tranny Ass" yields Title="Bang My"
	// because `tranny` sits mid-string.
	// PPV (Pay-Per-View) — wrestling/UFC/boxing event-delivery marker.
	// Non-transient: consumes the span so the keyword doesn't leak
	// into Title/Extra (different from Adult/Sport which keep the
	// matched word visible because their tokens are usually part of
	// the show title — "Brazzers Scene", "NBA 2026..."). "PPV" is
	// always a standalone tag, never the title itself.
	{FieldTypePPV, NewRegexpMatcher(`(?i)\b((PPV))\b`), nil},
	{FieldTypeSize, NewRegexpMatcher(`(?i)\b((\d+(?:\.\d+)?(?:GB|MB)))\b`), nil},
	// Quality. Second alternative handles the BD-prefix combined
	// marker "BD1080p" / "BD2160p" — common in anime fansub releases.
	// Captures just the "BD" span (the resolution part is left for
	// FieldTypeResolution below). The MapTransformer below canonical-
	// ises every Quality value to a stable token so downstream
	// consumers don't have to handle case/format variants.
	{FieldTypeQuality, NewRegexpMatcher(
		`(?i)\b((`+qualityAlternation+`))\b`,
		`(?i)\b((BD))(?:[0-9]{3,4}p|[248][Kk])\b`,
	), qualityTransformer},
	// Resolution. First alternative handles the BD/UHD-prefix anime
	// release convention: "BD1080p", "UHD2160p". The standard
	// `\b\d{3,4}p\b` form misses these because there's no word/non-word
	// boundary between "D" and "1" (both word chars), so "1080p" inside
	// "BD1080p" leaks. Inner capture stays "1080p" so Resolution.Content
	// is consistent regardless of source prefix; the outer span eats
	// the "BD"/"UHD" prefix too, keeping it out of Title/Extra.
	//
	// Third alternative is the frame size "1920x1080" / "1280X720" /
	// "720×576". Left unclaimed it reached Season, whose `01x05` arm reads
	// the last two digits of the width and the first of the height:
	// "Show - 05 (1920x1080)" was season 20, "Show (1280x720)" season 80
	// episode 720 — about 219k episode rows from ~10.6k resources in
	// production sat on seasons 20/80/40/60/68, with wrong season pages
	// and no episode metadata. Resolution runs before Year, Season and
	// Episode, so the claimed span is gone for all three (past "×" the
	// width also read as year 1920). ResolutionTransformer decides the
	// label. Both sides are 3-4 digits so "01x05", "2026x29" and the
	// audio-track count "2xRus" never match; the height starts at 200
	// because no frame is 100-199 lines tall while a daily show's
	// year×episode is ("Show.2025x150" keeps season 25 episode 150).
	// No `\b` on the left, and a "p" or "i" on the right: "HD1920x1080",
	// "1920x1080p", "1440x1080i" kept the season read (2026-12-21, 1/16
	// sample of names with a frame size: 54 glued on the left, 598 with
	// the "p").
	//
	// FieldTypeFrameSize claims what Resolution leaves: the size beside a
	// label ("1080p 1920x1080", one match per field), and a 3-digit width
	// over a height under 200 ("180x180", a VR field of view: no year, so
	// no year×episode, but no resolution either). TorrentInfo has no
	// field for it, so the size only leaves Season, Episode and Title.
	// ponytail: a year×episode past 199 ("2025x215") reads as a frame
	// size; a width list if it shows up in numbers. The aspect ratios
	// "4x3" and "16x9" are claimed too: they read as season 16 episode 9
	// and turned a 62-file clip pack into a series.
	{FieldTypeResolution, NewRegexpMatcher(
		`(?i)\b((?:BD|UHD|HD)([0-9]{3,4}p|[248][Kk]))\b`,
		`\b(([0-9]{3,4}p|[248][Kk]))\b`,
		`(?:^|[^0-9])(([0-9]{3,4}[xX×](?:[2-9][0-9]{2}|[0-9]{4}))[pPiI]?)\b`,
	), NewResolutionTransformer()},
	{FieldTypeFrameSize, NewRegexpMatcher(
		`(?:^|[^0-9])(([0-9]{3}[xX×][0-9]{3,4}|[0-9]{4}[xX×](?:[2-9][0-9]{2}|[0-9]{4}))[pPiI]?)\b`,
		`(?:^|[^0-9])((4[xX]3|16[xX]9))(?:[^0-9]|$)`,
	), nil},
	{FieldTypeBitrate, NewRegexpMatcher(`(?i)\b(([0-9]+[KMGT]bps))\b`), nil},
	// ColorDepth covers SDR/HDR variants plus the "N-bit" / "Nbit"
	// suffix common on anime encodes ("10bit", "10-bit", "8-bit").
	{FieldTypeColorDepth, NewRegexpMatcher(`(?i)(([HS]DR(?:[0-9]{0,2})?\+?|(?:8|10|12)[\s-]?bit))`), nil},
	// Codec — added HEVC (H.265 alias) and AV1.
	// Codec. First two alternatives consume the combined "x265.HEVC" /
	// "x264.AVC" / "HEVC.x264" forms so the alias half doesn't leak
	// into Extra (test 159 = a "...x265.HEVC-PSA.mkv" release used to
	// stash HEVC in Extra). Inner capture stays the canonical name.
	// MapTransformer normalises h.264 / H265 / HEVC / AVC variants
	// to "x264" / "x265" so downstream consumers see one stable token.
	{FieldTypeCodec, NewRegexpMatcher(
		`(?i)\b(([hx]\.?26[45])[\s.-]?(?:HEVC|AVC))\b`,
		`(?i)\b((?:HEVC|AVC)[\s.-]?([hx]\.?26[45]))\b`,
		`(?i)\b((xvid|divx|[hx]\.?26[45]|hevc|av1))\b`,
	), codecTransformer},
	// Audio — extended with Atmos/TrueHD/EAC3/FLAC/DDP and channel
	// counts (7.1/5.1/2CH/6ch) so newer encodes don't leak these
	// markers into Title or Extra. Order: longer / more specific
	// alternations first so a "DTS-HD MA" match doesn't get cut
	// short by the bare "DTS" alternative.
	{FieldTypeAudio, NewRegexpMatcher(`(?i)\b((DTS[\s.-]?HD(?:[\s.-]?MA)?|TrueHD|Atmos|E[\s.-]?AC3|FLAC|MP3|DDP[\s.]?[57]\.[01]|DDP|DD\+?5\.?1|DD5\.?1|Dual[\- ]Audio|LiNE|DTS|AAC[.-]LC|AAC(?:\.?2\.0)?|AC3(?:(?:[\s-]+)?\.?5\.1)?|[5-9]\.1|[5-9]ch|2CH))\b`), nil},
	// Third pattern: CN "visit our site for more" banner in fullwidth
	// brackets, anywhere in the name — "【更多高清电影请访问 <site>】<title>".
	// Keyed on the banner verbs (更多 / 请访问 / 访问 / 訪問) rather than
	// on any `【…】` so fansub group tags are untouched. Unanchored: the
	// leading form leaked into Title verbatim, the trailing form only
	// survived because Year/Resolution cut Title short (weekly skiplist
	// mining 2026-09-07, 23 rows/month).
	{FieldTypeWebsite, NewRegexpMatcher(
		`^((www\.[a-zA-Z0-9][a-zA-Z0-9-]{1,61}[a-zA-Z0-9]\.[a-zA-Z]{2,}))`,
		`^(\[ ?([^\]]+?) ?\])`,
		`(【([^】]{0,60}(?:更多|请访问|訪問|访问)[^】]{0,60})】)`,
	), nil},
	// Scene-release date. Runs BEFORE Year + Episode so the year-shaped
	// trailing group in "DD.MM.YYYY" doesn't get split between Year and
	// Date, and so the 2-digit groups in "YY.MM.DD" don't get eaten by
	// the Episode `\d{2,3}` patterns.
	//
	// Adult releases dominate this pattern (Blacked.18.03.21.Lana,
	// hegre 23 08 22 allie, Studio - Title (27.02.2026)). The 2-digit
	// year is unambiguous because `\b` denies matches inside 4-digit
	// year tokens (so "2014 11 10" wrestling broadcast dates stay
	// untouched and reach the Year/Episode pipeline).
	//
	// The DateTransformer normalizes all three input shapes to
	// "YYYY-MM-DD" and validates month/day ranges; out-of-range
	// triplets fall through unmatched.
	{FieldTypeDate, NewRegexpMatcher(
		// YYYY-MM-DD / "YYYY MM DD" — ISO-style and broadcast convention
		// (wrestling, NBA, NHL releases all use 4-digit year first).
		// Anchored to 19/20-prefix year to keep "1080 12 34" resolution
		// + size combos from false-matching.
		`(\b((?:19|20)\d{2}[.\s_\-]\d{1,2}[.\s_\-]\d{1,2})\b)`,
		// DD-MM-YYYY unwrapped (European broadcast convention, e.g.
		// Russian sports rips "Хоккей НХЛ ... 04.05.2026.mkv").
		// Anchored to END of filename (optionally followed by a
		// container extension) so the Russian SATRip episode-pack
		// convention "Show.NN.YYYY.SATRip.avi" — where NN is the
		// episode index, not a day-of-month — keeps reading as
		// Episode + Year via the existing `.NN.YYYY.<rip>` pattern.
		// Year anchor on 19/20 prefix prevents matches like
		// "12.04.5060".
		`(\b(\d{1,2}[.\s_\-]\d{1,2}[.\s_\-](?:19|20)\d{2})\b)(?:\.[a-z0-9]{2,4})?$`,
		// YY-MM-DD (scene-release shorthand: "Blacked.18.03.21").
		`(\b(\d{2}[.\s_\-]\d{2}[.\s_\-]\d{2})\b)`,
		// DD.MM.YYYY in parens (European convention, common inside
		// adult-release tags: "Studio - Title (27.02.2026) rq.mp4").
		`(\((\d{1,2}[.\s_\-]\d{1,2}[.\s_\-]\d{4})\))`,
	), NewDateTransformer()},
	// Year is matched BEFORE Season/Episode so 4-digit year-shaped numbers
	// are consumed first. Otherwise the `(-\s+\d+)` episode pattern below
	// would happily eat "- 1997)" out of "(1990 - 1997)" and write it into
	// Episode, leaving Year to pick up the leftover. Same for "2026x29"
	// where the season/episode regex would otherwise match "26x29" against
	// the year's last two digits.
	//
	// Year-range patterns (e.g. "S01-S12.2007-2019" on long-running series)
	// must be consumed before the single-year matcher — its `last` policy
	// would otherwise pick the END of the run as the canonical year, which
	// neither TMDB nor OMDB indexes (the show is filed under its premiere
	// year). Group 2 captures the FIRST year in the range; group 1 captures
	// the whole "YYYY-YYYY" segment so it gets stripped from the title.
	//
	// A year to come (yearToCome) is none.
	{FieldTypeYear, yearMatcher, nil},
	// First alternative captures season ranges like "S01-S12" so they
	// get stripped from the title — otherwise long-running series leak
	// the range into the title ("The Tin Lamp Society S01-S12") and
	// TMDB Search is run on garbage. Group 2 is the FIRST season number.
	//
	// "S01E02" / "S04x01" and the bare-digit "01x05" / "1e05" are two
	// arms, so the bare one can need a non-letter, non-digit in front
	// (Go's \b is ASCII-only; "Saltm4r1e5" is no season 1) and a digit
	// after the "e" (a hash's "65EK84" is no season 65). It lets
	// "19"/"20" or "s19"/"s20" stand in front, so a daily show's
	// "2026x29" keeps season 26 and "S1948E21" season 48 as before (both
	// out of scope here; without it the guard turned 11 cartoon
	// resources of the 2026-12-20 adult export adult again: no season,
	// no marker for R1 to clear behind). The `x` needs the episode digit
	// after it: the Russian audio-track count "2xRus" / "3xUkr" is a
	// digit and an `x` too, and read as season 2 it turned a film into a
	// series. The same guard on the "S" arm changed 46 rows of the
	// samples, glued "<Name>S02E01" titles one way and 2 hashes the
	// other, so it has none.
	//
	// The "bare season tag" form: a release like
	// "Kawaraita.No.Hoshi.S3.WEB-DL.1080p.mkv" carries the season as
	// just "S3" with no following episode marker. Without this pattern,
	// "S3" would leak into the title (TMDB then misses because the show
	// is indexed as "Kawaraita no Hoshi", not "Kawaraita No Hoshi S3"),
	// AND the missing season trip hasSeasones=false → media-type
	// classifier falls into MovieMultiple for what is really one season
	// per torrent. It runs after the S01E01 / 01x05 forms so they still
	// win when an episode marker is present.
	//
	// The word arm reads "Season 2", "Season.03", "Series 1" (British for
	// season) and "Сезон 1" anywhere in a segment, and takes the words
	// out of the Title. Until 2026-12-21 it was anchored to the start of
	// a segment, because mid-name the word can be a film's title
	// ("Quiet Season 2 (2008)"); seasonWordGuard now keeps that one, the
	// word and its number followed by a year, in the title. Measured
	// on the 1/16 prod sample of paths with a season word, anchored →
	// anywhere: 4,477 rows gain the season their nearest SxxEyy or
	// season folder names and 253 lose it (111 S00 specials that enrich
	// filled from a "Season 01" folder until parseItem kept an explicit
	// S00, 127 of one pack whose root "Series 1" beats its "Season 2"
	// folder, 14 where the reference itself is wrong). 96 resources turn
	// from movie to series: 6 are
	// films (4 of one film titled "<Word> Season 3" with its year, a
	// "<Word> Season 2.mkv" sequel, a "Season 1 the Movie"), 23 adult,
	// promo, sport or course clips, 67 series or episodes stored as
	// films. Leaving "<word> N <year>" anchored would save those 4 and
	// lose 99 episode rows of 6 "<Show> - Season 04 (2011)" folders.
	//
	// A list or range ("Seasons 1-3", "Season 1 to 6", "Series 1 & 2",
	// "Season 1 – 3", a truncated "Seasons 20-") names no one season: its
	// content is not a number, so MapField leaves Season 0 while the
	// words still leave the Title; a deeper "Season 2" folder then
	// supplies the season. A hyphen with spaces around it is a range only
	// after the plural or inside brackets ("Seasons 1 - 5",
	// "[Season 1 - 4]"): unbracketed, "Series 1 - 10" is season 1
	// episode 10.
	// Between the word and the number only one run of spaces, a dot or a
	// hyphen: "2nd Season - 03" is episode 3 of season 2, not season 3,
	// and "17 сезон. 22 выпуск" not season 22. Neither a digit nor a "-"
	// may follow, so "SERIES 1-110" (an episode range) gives nothing. The
	// Cyrillic word needs no \b of its own: the letter class in front
	// covers it. The ordinal arms read "2nd Season" and "Second Season"
	// as season 2, and run before the word arm, which would otherwise
	// take "Season 05" out of "2nd Season 05" as season 5.
	//
	// Further arms the 2026-12-21 replay of the branch against main asked
	// for, each where its marker used to be read only by luck of a seam:
	// "T01E02" / "T08EP06" (Spanish and Portuguese "temporada"),
	// "<Word>1x02" glued to a word (Spanish packs; a letter or digit
	// after it is a hash, 34 of the 52 glued shapes in the corpora),
	// "Chapter1 EP04" (the chapter is the season), and the season word
	// in the corpora's other languages (seasonWordAlternation).
	//
	// The `\se` arm ("1 E") went with it. Of the 327 rows it set in the
	// 1/256 sample, 189 were "Season 1 Episode 3" seams that the word arm
	// now reads, and of the other 138 all but one were misreads: "DDP 5 1
	// English", "02_EMX125", "<clip> 11 exp", "- 14 END". ponytail: a
	// season number glued in front of "EP" ("<Title> 2 Ep01", "<Title>5
	// EP28") goes with it; across the samples that seam set 63 rows, 27
	// right and 36 not ("Week 21 Ep121", "Mk5 EP03", "NCED01_EP02",
	// "CASOS 1, 2 e 3"). An arm for it if the right ones matter.
	//
	// The CRC claim runs first: an 8-hex fansub CRC ("[2E0F5096]",
	// "(1EB90D92)") held the "2E0" / "1E" the arms above read as a
	// season. 260 episode rows of the 1/256 sample took their season
	// from one (1,947 of the 1/16 sample's CRC-tagged rows); the guard
	// of the bare-digit arm leaves 71 (577), the claim 1 (14).
	// TorrentInfo has no field for it.
	{FieldTypeCRC, NewRegexpMatcher(`(\[([0-9A-Fa-f]{8})\])`, `(\(([0-9A-Fa-f]{8})\))`), nil},
	{FieldTypeSeason, &seasonWordGuard{NewRegexpMatcher(
		`(?i)\b(s(\d{1,2})\s*[-–—]\s*s\d{1,2})\b`,
		`(?i)(s([0-9]{1,2}))(?:e|x[0-9])`,
		`(?i)(?:^|[^\p{L}\p{N}])(t([0-9]{1,2}))ep?[0-9]`,
		`(?i)(?:^|[^\p{L}\p{N}])(?:s?(?:19|20))?(([0-9]{1,2}))(?:e[0-9]|x[0-9])`,
		`\p{L}(([0-9]{1,2}))[xX][0-9]{2}(?:[^\p{L}\p{N}]|$)`,
		`(?i)\b(s([0-9]{1,2}))\b`,
		`(?i)\b(chapter[\s.]?([0-9]{1,2}))[\s.-]*ep[\s.]?[0-9]`,
		`(?i)(?:^|[^\p{L}\p{N}])(seasons(?:\s+|[.-])?([0-9]{1,2}\s+-\s+[0-9]{1,2}))(?:[^0-9-]|$)`,
		`(?i)[\[(]\s*((?:seasons?|series|`+seasonWordAlternation+`)(?:\s+|[.-])?([0-9]{1,2}\s+-\s+[0-9]{1,2}))\s*[\])]`,
		`(?i)\b(([0-9]{1,2})(?:st|nd|rd|th)[\s.]+season)\b`,
		`(?i)\b((`+ordinalAlternation+`)[\s.]+season)\b`,
		`(?i)(?:^|[^\p{L}\p{N}])((?:seasons?|series|`+seasonWordAlternation+`)(?:\s+|[.-])?([0-9]{1,2}(?:(?:-|\s*(?:[,&+–—]|to|and)\s*)[0-9]{1,2})*-?))(?:[^0-9-]|$)`,
		// The number in front of the word: "2 сезон", "1. Sezon", "4 Season";
		// not the end of a range ("1-15.season").
		`(?i)(?:^|[^\p{L}\p{N}-])(([0-9]{1,2})(?:\.\s?|\s)(?:season|`+seasonWordAlternation+`))(?:[^\p{L}]|$)`,
		// "<Show> - Temp.5 [HDTV][Cap.515]": the Spanish word cut short.
		`(?i) - (temp\.([0-9]{1,2})) `,
		// "[Cap.509]", "[Cap.1708]": season 5 episode 09, season 17 episode
		// 08 in names of Spanish releases, the folder's "[Cap.101_108]"
		// too. Last: a "Temporada 5" beside it leaves the Title only
		// through its own arm.
		`(?i)\[cap\.?\s?(([0-9]{1,2}))[0-9]{2}[\]\s-]`,
	)}, ordinalTransformer},
	{FieldTypeScene, NewRegexpMatcher(`(?i)(^S([0-9]{2}))`, `(?i)(Scene([0-9]{2}))`), nil},
	// Anime release-segment kind tag — runs BEFORE Episode so the Kind
	// word gets its own short span. Episode pattern then sees the Kind
	// span as already-taken and trims its own match to just the trailing
	// digit. Restricted to unambiguous anime abbreviations
	// (ONA/OVA/OAD/NCOP/NCED) so movie titles containing "Special" /
	// "Movie" / "Trailer" don't false-fire.
	{FieldTypeKind, NewRegexpMatcher(`(?i)\b((` + kindAlternation + `))\b`), nil},
	// Episode digit count capped at 3. Anything longer (4+ digits) is
	// always a year, size, codec tag, or some other false-positive — there
	// are no real shows with 1000+ episodes packaged into a single torrent.
	// Without the cap, "- 1997" / "- 1046" / "- 1080p" off a movie filename
	// would write into Episode and flip the whole torrent into series.
	//
	// Third alternative covers the Russian SATRip/dotted-format convention:
	// "ShowName.NN.YYYY.Quality.ext" (e.g. "Polustanki-2.01.2015.SATRip.avi") —
	// a 20-file release pack that without this pattern produced 20 distinct
	// movies with no episode, falling into MovieMultiple and firing one AI
	// call per file. Two-digit minimum prevents "Hinge.7.2010" / "Harbor.4.1985"
	// movie-sequel filenames from false-matching (single-digit sequels are
	// not zero-padded; episode numbers conventionally are).
	//
	// Pattern 2 stays a strict `[ex]NN` form so codec/group letters
	// trailed by digits (e.g. "hegre 23" — `e` + space + 23) don't
	// false-fire. The verbose `epNN` / `Episode NN` / `ep 07` anime
	// conventions get their own alternative (pattern 5) below where the
	// longer-prefix anchor (`ep` / `episode`) provides enough context
	// to allow an optional separator. Digit count widened to 2-3 so
	// long anime runs ("ep123") parse.
	//
	// Fourth alternative is the "<NN> - <Title>" form: the episode number
	// precedes the dash with the episode title trailing
	// ("Kazeshima 20 - Paper Kite Haru", "Vera Lavrova 02 - Серия").
	// Allows both space- and dot-separated filenames; requires a Unicode
	// letter (\p{L}) after the dash so any digit-NN-dash-NN combos (e.g.
	// "11.10.WS") can't false-fire.
	{FieldTypeEpisode, &episodeGuard{NewRegexpMatcher(
		`(-\s+([0-9]{1,3})(?:[^0-9]|$))`,
		`(?i)([ex]([0-9]{2,3})(?:[^0-9]|$))`,
		`(\.([0-9]{2,3})\.(?:19|20)[0-9]{2}\b)`,
		// Order matters: the `ep`/`episode` arm runs BEFORE the generic
		// "NN-dash-Letter" arm so a release like "ep 07 - Escape from
		// Dock 1" consumes the full "ep 07 " span (leaving title clean)
		// instead of bottom-up "07 - E" leaving "ep" attached to title.
		`(?i)((?:episode|épisode|ep|chapter|глава|серия)[\s.\-_]?([0-9]{1,4})(?:[^0-9]|$))`,
		// "[Cap.509]": season 5 episode 09 in names of Spanish releases;
		// the Season arms read the 5.
		`(?i)\[cap\.?\s?[0-9]{1,2}(([0-9]{2}))\]`,
		`(?i)(?:[0-9](?:st|nd|rd|th)|`+ordinalAlternation+`)[\s.]+season[\s.]+(([0-9]{1,3}))(?:[^0-9]|$)`,
		// Outer capture deliberately STOPS at the trailing dash —
		// the `\p{L}` letter requirement stays in the overall regex
		// to anchor "NN - <Letter>" form but does NOT get consumed
		// into the match span. Otherwise the first letter of the
		// following word (e.g. "K" of "Kazeko, Go Ahead") got
		// pulled into Episode's consumed range and corrupted Title/
		// Extra downstream.
		`(\b([0-9]{2,4})[\s.]+-)[\s.]+\p{L}`,
		// Russian "NN серия <show>" naming. Aleksan55 rips and similar
		// Cyrillic SATRip/DVDRip releases put the episode number before
		// the word "серия" (= "episode"). Pattern matches the digit run
		// + separator + "серия"; the trailing word is consumed so the
		// title parser doesn't keep "серия" attached to the show name.
		`(?i)(\b([0-9]{1,3})\.?[\s._]+(?:`+episodeWordAfterNumberAlternation+`))(?:[^\p{L}]|$)`,
		// Show.NN.<Quality> dotted Russian DVDRip convention without a
		// year anchor — "Медные ворота.01.DVDRip-SVAT.avi". The
		// trailing token must be a rip-form quality keyword
		// (qualityRipForms — shared with the Quality field-parser but
		// excluding broadcast/cam variants). Broadcast forms are
		// omitted because PPV events ("UFC.179.PPV.HDTV") put the
		// event id right before the broadcast marker, which would
		// false-fire episode=179. Two-digit minimum keeps single-digit
		// movie sequels ("Hinge.7.BluRay") from matching.
		`(?i)(\.([0-9]{2,3})\.(?:`+qualityRipForms+`)\b)`,
		// Anime sub-episode types: digit AFTER a Kind tag (ONA/OVA/etc.).
		// Kind word itself is captured by FieldTypeKind below — this just
		// extracts the trailing index. Shape of a real torrent:
		// "[Cleo]Ignis_Fatuus_-_ONA_01_(Dual Audio…).mkv" (underscores → spaces
		// before parsing, so matcher sees "Ignis Fatuus - ONA 01 …").
		`(?i)(\b(?:`+kindAlternation+`)[\s.]+([0-9]{1,3})(?:[^0-9]|$))`,
		// Title-trailing 3-digit episode index. Catches the
		// "<Show> NNN [<Quality>]" convention used by Brazilian-PT
		// anime fansub releases — a real 153-file torrent had files of
		// shape "[AT] Thunder Kite Clássico NNN [480p] (Legendado).mkv"
		// (title changed here), none of which any prior
		// pattern caught, producing 153 distinct MovieMultiple rows
		// and 153 redundant Claude calls.
		//
		// Strictly 3-digit. Two-digit zero-padded forms (0N, 0NN) were
		// considered but regressed adult release-date packs where the
		// filename embeds `YY MM DD`: "hegre 23 08 22 allie" would
		// match " 08 " and corrupt Episode and Title. Real-world
		// episode packs reach 100+ entries anyway (anime/long-runners),
		// so the 3-digit restriction keeps the high-volume cases while
		// dropping the FP-prone short ones — those still get caught
		// by the existing `\b\d{2}[\s.]+-[\s.]+\p{L}` pattern when the
		// release format follows the "- 01 - Title" convention.
		// Anchored on `\s+` both sides so dotted-separator filenames
		// ("Some.Movie.300.x264.mkv") and immediately-trailing markers
		// ("1080p" → has 'p' after, no space) are immune.
		`(\s+([0-9]{3})\s+)`,
		// "<NN>. <Title>" prefix form used by Russian "Files-x" release
		// group convention (two real torrents, "Узелок.2025" and
		// "Медная стрела.2025" here — 8 and 4 files respectively
		// of shape "NN. Title.Year.Quality.Files-x.ext"). The dot-then-
		// SPACE separator after the digits is the distinctive signal —
		// dotted-only filenames ("12.Years.a.Sailor.2013") have NO space
		// after the leading-digit dot and stay immune.
		`(^([0-9]{2})\.\s+)`,
		// Fansub names that carry no "- NN" and no episode word, last so
		// every marker above wins. Before them a CRC tag gave such a pack
		// a season ("[9E3EE516]" read S9E3) and it stayed a series; once
		// CRCs stopped reading as seasons it became MovieMultiple. Counted
		// on the five replay corpora (2026-12-21), files gaining an episode
		// per arm, in order: 1,308 in 102 resources, 123 in 9, 1,092 in
		// 23, 338 in 16, 104 in 15. No film among the 100 of them read,
		// though a single "[Grp] <Film> 13 [1080p].mkv" would lose its 13
		// to the first.
		//
		// "[Grp] <Show> NN (BD 1080p...)", "[Grp] <Show> 01v2 [CRC]",
		// "[Grp].<Show>.01.[1280x720]": two or three digits after a
		// leading [Grp], before a bracket that opens on release tags, a
		// frame size or a CRC.
		`^[\[【][^\]】]*[\]】][^\[\]()]*?[\s.](([0-9]{2,3}))(?:v[0-9])?[\s.]*[\[(](?:[^0-9\])]|[0-9]{3,4}[xXpP×]|[0-9A-Fa-f]{8}[\])])`,
		// "[Grp] <Show> 10 SD", "(site)<Show> 08 WEBDL 1080p", "[Grp] <Show>
		// 40 HD1080": the same number before a release word (79 files in
		// 12 resources of the corpora, all episodes).
		`(?i)^[\[【(][^\]】)]*[\]】)][^\[\]()]*?[\s.](([0-9]{2,3}))(?:v[0-9])?[\s.]+(?:SD|HD|HD[0-9]{3,4}|WEB-?DL|WEBRip|BD|BDRip|DVDRip|[0-9]{3,4}p)(?:[^a-z]|$)`,
		// "[Grp] <Show> #01 (...)". Only after a leading [Grp]: a clip pack
		// numbers its files "#10 <Name>, <Name>.mp4" (923 files of one).
		`^[\[【][^\]】]*[\]】][^#]*(#([0-9]{1,3}))(?:[^0-9]|$)`,
		// "第01話", "第01话", "第01集", "第85回".
		`(第\s*([0-9]{1,4})\s*[話话集回])`,
		// "[Grp][<Show>][01][DVDRip]...", then "<Show>_[01]_[Grp]_[WEBRip]...",
		// which episodeGuard refuses where the number is a film's.
		`\]\s*(\[([0-9]{2,3})(?:v[0-9])?\])`,
		`\s(\[([0-9]{2,3})(?:v[0-9])?\])`,
		// "[Grp] <Show> - 1086 [1080p]": four digits, beyond the cap above,
		// after " - " and before a bracket; a year there is Year's already
		// or, one to come, a film's (episodeGuard),
		// and "<Title> ... - 1046" at the end is a release group.
		`(-\s+([0-9]{4}))\s*[\[(]`,
	)}, nil},
	{FieldTypeRegion, NewRegexpMatcher(`(?i)\b(R([0-9]))\b`), nil},
	{FieldTypeLanguage, NewRegexpMatcher(`(?i)\b((rus\.eng|ita\.eng))\b`), nil},
	{FieldTypeSBS, NewRegexpMatcher(`(?i)\b(((?:Half-)?SBS))\b`), nil},
	{FieldTypeContainer, NewRegexpMatcher(`(?i)\b((MKV|AVI|MP4|WEBM))\b`), nil},
	// FieldTypeStudio captures:
	//   1. Streaming-platform tags (AMZN/NF) — dropped from title before
	//      TMDB search.
	//   2. Studio-with-year inside brackets ("[Studio YYYY]") for
	//      anime-fansub release annotations.
	//   3. Adult studios (shared alternation with the Adult detector —
	//      see `adultStudioAlternation` above). Extracting these into
	//      Studio cleans the title and makes the studio name available
	//      as structured metadata downstream.
	{FieldTypeStudio, NewRegexpMatcher(
		`(?i)\b((AMZN|NF))\b`,
		`(\[ ?([^\]]+?)[\s.]?[0-9]{4}\])`,
		`(?i)\b((`+adultStudioAlternation+`)(?:x[a-z]+)?)\b`,
	), titleTransformer},
	// "rip by <Name>" Russian release attribution. Aleksan55 SATRip and
	// similar fan-encoded packs trail every filename with "rip by X",
	// which otherwise leaks into Title and confuses TMDB/AI matching
	// ("<Сериал> rip by Aleksan55" vs the show title "<Сериал>").
	// Captures the attribution + ripper handle and stores it on RipBy.
	// Must run AFTER Container so the regex's `\S+` tail doesn't steal
	// "Aleksan55.mkv" — Container's span trims us back via getAvailable.
	{FieldTypeRipBy, NewRegexpMatcher(`(?i)(\brip\s+by\s+(\S+))`), nil},
}

// adultMatcher carries the FieldTypePorn detection regexes. Each pattern
// is a separate regex so the matcher's "first hit wins" semantic still
// works; only the bool flag matters — the captured content itself is
// discarded. Parse runs every pattern again when the flag is set
// (adultOutsideReleaseTags) and takes the start of group 2 as the
// position of the hit, so group 2 must stay the marker word itself.
//
// Cyrillic and CJK patterns use a non-capturing `(?:^|[^...])` prefix
// guard instead of `\b` because Go's RE2 `\b` only recognizes ASCII
// word characters. Without the guard, `трах[...]` would false-match
// "страх" (fear) and similar.
//
// Used downstream to skip Claude-backed enrichment for the ~30-40%
// of negative-cache traffic that is porn/JAV/cam content (see
// ai_enrich.query telemetry 2026-05-11).
var adultMatcher = NewRegexpMatcher(
	// Explicit XXX scene tag. Kept first for backwards compatibility
	// — existing golden_file_083 expects this exact match.
	`(?i)\b((X{3}))\b`,
	// Flag-only adult brands: InTheCrack (skip-list 2026-10-12), then
	// the 2026-10-19 and 2026-11-02 skip-list brands (the brand often
	// sits only in the parent path). Their own entry rather than
	// adultStudioAlternation, so the Studio field, and with it the
	// metadata mapper input, is unchanged. `naughtyamericavr` is here
	// because the studio entry's trailing `\b` fails on the glued VR
	// sub-label.
	`(?i)\b((inthecrack|asian[\s.-]+domestic[\s.-]+zone|jacquieetmicheltv|xdreamstv|bbcpie|chaturbate|vrbangers|bangbus|pornnow|transsensual|shoplyfter|abbywinters|pacopacomama|jockpack|firstanalquest|ftvgirls|digital[\s.-]?playground|girlfriends[\s.-]?films|naughtyamericavr))\b`,
	// English single-occurrence keywords. All of these are
	// effectively never found in non-adult release names.
	// `creampie[ds]?` covers the `creampied` / `creampies` suffixed
	// forms — the prior `creampie\b` form failed on those because
	// `d`/`s` is a word char so `\b` didn't fire (audit 2026-05-18).
	`(?i)\b((porn(?:o|hub|star)?|hentai|gangbang|bukkake|deepthroat|fisting|cums?hot|cum(?:ming)?|blowjob|handjob|footjob|threesome|creampie[ds]?|squirter|squirting|cuckold|stepmom|stepdad|stepsis|stepson|stepbro|stepsister|stepdaughter|stepbrother|stepfather|stepmother|hotwife|pawg|gloryhole|nudism|nudist|camgirl|camslut|masturbat[a-z]*|fingering|titties|titty|titjob|titfuck|fetish|fuckermate|blackzilla|tranny|trannys|trannies|twink|pmv|anal\d*|pussy|busty|bigtit|bigass|sluts?|slutty|milfs?|tits|boobs?))\b`,
	// NOTE (review 2026-08-18): the 17.08 skip-list additions `fuck[a-z]*`,
	// `cocks?` and `slut[a-z]*` were trimmed — the open forms false-positive
	// on mainstream releases the 2-week ai_enrich.query window never saw:
	// Swedish compounds ("Slutspel"/"Slutet", slut = "end"), Fucking.Norrvik
	// (1998), Zero.Fucks.Left (2021), A.Cock.and.Bull.Tale (2005). What
	// remains: `sluts?|slutty` above (Swedish compounds no longer match),
	// and fuck/cock moved into the phrase tier below where they need an
	// adult-shaped object next to them.
	// Adjective+sexual-noun composites — none of these phrases occur
	// in legitimate media titles. Covers the "rough face fuck",
	// "fucked hard", "deep throat", "brutal anal" shape that's
	// pervasive in adult listings but missed by single-word keywords.
	// Audit 2026-05-18: "faphouse - amira mae - tight 19 yr old
	// latina rough face fuck fucked hard & creampied" had zero
	// single-word matches before this rule.
	`(?i)\b((face[\s.-]?fuck(?:ed|ing|s)?|fuck(?:ed|ing|s)[\s.-]+(?:hard|raw|rough|deep|by)|fuck(?:ed|ing|s)?[\s.-]+(?:a[\s.-]+)?(?:hot|teen|horny|busty|tight|bbw|milfs?|sluts?|whores?|babes?|pussy)|inch(?:es)?[\s.-]+of[\s.-]+cocks?|(?:rough|brutal|raw|deep|wild)[\s.-]+(?:sex|fuck|anal|throat|pussy)|barely[\s.-]?legal|teen[\s.-]?(?:slut|whore)|amateur[\s.-]?(?:wife|couple)|big[\s.-]?(?:tits?|ass|cock|dick)))\b`,
	// Adult studios / sites (case-insensitive). Curated from
	// ai_enrich.query — every name here was observed dominating
	// the negative cache (milfy alone: 106 rows). The list itself
	// lives in `adultStudioAlternation` so FieldTypeStudio can
	// extract the matched name into Studio without duplicating
	// the alternation.
	`(?i)\b((`+adultStudioAlternation+`)(?:x[a-z]+)?)\b`,
	// Bestiality phrases — explicit "dog/zoo/horse + sex/fuck/porn"
	// and the "art of zoo" series of bestiality torrents.
	`(?i)\b((art\s+of\s+zoo|(?:dog|zoo|horse|animal)\s+(?:sex|fuck|porn|cum)))\b`,
	// "bate" cam-girl convention: handle + "bate" + 6+ digit
	// timestamp ("alinajellybeana bate 090607 stickam"). Plain
	// "bate" alone would clash with "Bates Harbor" etc., so require
	// the trailing date.
	`(?i)((bate)[\s\-_]\d{6,})`,
	// "of - " / "of – " — OnlyFans abbreviation at the start of a
	// title. Standalone "of" is too common to match unanchored.
	`(?i)^((of\s*[\-–]\s))`,
	// BBC ("Big Black Cock") paired with an adult anchor word.
	// Excludes "BBC News", "BBC Earth", etc. — those have neither
	// these verbs nor matching nouns.
	`(?i)\b((bbc))\s+(?:cock|fuck|treat|surprise|crave|hungry|addict|obsess|loves?|monster|stretch|hung|breed|breeding|destroy|destroys|stretching|inches|fan|goddess|hotwife|wife|stud|stallion)`,
	// JAV studio code prefix + numeric serial. The required trailing
	// `\d{2,5}` disambiguates ambiguous prefixes like APNS (Apple
	// Push Notification Service) — only "APNS-410" form fires, "APNS
	// notifications" stays clean. Separator between prefix and serial
	// is `[\s\-_.]*` (zero or more) — JAV codes appear as "ABP-123",
	// "ABP_123", "ABP.123", or after parser normalisation "ABP 123"
	// with a single space. The prefix alternation lives in
	// `javPrefixAlternation` (grouped by studio for readability;
	// also documents which prefixes were pruned to avoid English-word
	// collisions).
	`(?i)\b((`+javPrefixAlternation+`)[\s\-_.]*\d{2,5}(?:-?[a-z]{1,3})?)\b`,
	// Russian explicit markers. (?i) lets uppercase forms ("Трахаю")
	// match the lowercase alternation. Non-Cyrillic prefix guard
	// prevents false matches like "страх" (fear) → "трах".
	// `сводн<case>\s+(сестр|брат)` — Russian "stepsibling" phrase,
	// near-exclusively used in incest-themed adult releases. Plain
	// `сводн` would FP on "сводный закон" / "сводная таблица" (sum
	// chart) so we require the explicit family-member follow-up.
	`(?i)((?:^|[^а-яА-Я])(трах[аеёиоунюя]|еб[аеёилоутю]|инцест|шлюх|минет|дрочи|кримпай|пизд|сперм|порно|сводн(?:ая|ый|ого|ой|ому)[\s_]+(?:сестр|брат)))`,
	// Chinese adult markers — uncensored / leaked / explicit body
	// terms / adult-BBS shorthand. No CJK prefix guard: these tokens
	// don't appear inside other common Chinese words, and Chinese
	// titles concatenate ideographs (so "[^CJK]" would block real
	// hits like "极品...内射" mid-string).
	// Weekly skiplist mining 2026-09-07 added 做爱/做愛, 少妇/少婦, 爆乳,
	// 美乳, 口交, 人妻 (each ≥3 rows/week, 0 FP). 偷情 was seen too but is
	// deliberately absent — it is the CN release title of a mainstream 2004 drama.
	// 中文字幕 does not count next to a resolution or source tag (R2 in
	// adultOutsideReleaseTags, 2026-12-20).
	`((无码|無碼|中文字幕|流出|探花|美穴|馒头|内射|中出|偷拍|啪啪|淫|网黄|網黃|巨乳|自慰|性爱|肉棒|耳舐め|做爱|做愛|少妇|少婦|爆乳|美乳|口交|人妻))`,
	// Chinese / paywall-rip filename prefix: `<prefix>.<tld><sep>` —
	// signature shape of paywall-scraped adult content from CN
	// forums (7q2.com@, 1357.vip-, big1357.com@, 135791.com@,
	// zxqwe.cc@). The site-id + glyph (`@`, `-`) is a content-
	// pirate convention and effectively never appears in legitimate
	// releases. Earlier version required digit-only prefix + `@`;
	// observed alphabetic prefixes ("zxqwe.cc@") and `1357.vip-`
	// (hyphen instead of `@`) so the alternation now covers both —
	// but with `[a-z0-9]{3,}` minimum to keep accidents like a stray
	// `it.com-X` shape from matching.
	// `[\s.]` between site-id and TLD instead of literal `.` — observed
	// in-the-wild form is often space-separated after the parser's
	// internal normalisation (e.g. `135791 com@pfes-126-c`,
	// `7q2 me@juvr00260 1`). Audit 2026-05-18 found 38 hits of
	// `135791 com@` slipping past the dot-only form.
	`(?i)(([a-z0-9]{3,}[\s.](?:com|vip|net|cc|me|la|io|tv|xyz)[@-]))`,
	// [xfans] releaser tag — adult-exclusive in ai_enrich telemetry
	// (weekly skiplist mining 2026-08-03/10).
	`(?i)((\[xfans\]))`,
	// Bracketed CN adult-aggregator site tags. Named alternation ONLY —
	// generalising to "any bracketed domain" would flag mainstream
	// releaser tags ([ SiteName.com ], [TagX.to], [www.ExampleSite.com]).
	`(?i)(([\[【]\s*(?:thz\.la|thzu\.cc|52iv|mitaocang|psk\.la|4k2|mm3456)[a-z0-9.]*\s*[\]】]))`,
	// CN adult-forum hostnames that appear unbracketed.
	`(?i)\b((hhb-www\.[a-z0-9.]+|youivtv\.com))\b`,
	// "<SceneTitle>_s01_<PerformerName>_<PerformerName>_1080p.mp4": the file
	// names of one network's sites, "s01" the scene; read as season 1 it
	// would send the name to the title search and the AI. 55 torrents of the
	// 25 days before 2026-12-27, no series among them. Two names at least,
	// and none in capitals like the "_WEBRip_" of a series.
	`^(([A-Z][A-Za-z0-9-]+) s[0-9]{2} (?:[A-Z][a-z]+[A-Za-z]* )+[A-Z][a-z]+(?:[A-Z][a-z]*)+[0-9]? (?:[0-9]{3,4}p|[48]k)(?: [xh]26[45])?\.[a-z0-9]{2,4})$`,
	// SOD STARS-NNN JAV series. Hyphen REQUIRED and 3-4 digits — the bare
	// `stars` prefix was pruned from javPrefixAlternation ("Dallas Stars
	// 28" collision); the hyphenated catalog form has no such clashes.
	`(?i)\b((stars-\d{3,4}))\b`,
)

// sportMatcher detects FieldTypeSport — used downstream to skip AI
// enrichment on sports broadcasts (TMDB/OMDB/KPU don't index them
// and Claude has nothing to add).
//
// Four pattern groups:
//
//  1. League abbreviations as standalone tokens (NBA, NHL, WWE, ...).
//     The `\b...\b` word boundary keeps "Mr. NBA" / "NBA documentary"
//     flagged but skips substrings like "NB" inside "NBNA".
//  2. Multi-word competition names ("Premier League", "Champions
//     League", "World Cup"). The inter-token separator is `[\s._-]+`
//     (not bare `\s+`): the parser only rewrites underscores to
//     spaces, so the dotted scene form "Premier.League.2026" and the
//     hyphenated "Formula-One-2026" were slipping past — weekly
//     skiplist mining 2026-09-07.
//  3. Russian Cyrillic markers (НХЛ, КХЛ, РПЛ, хоккей, футбол).
//     Non-Cyrillic prefix guard prevents false matches inside
//     compound words.
//  4. Football fixtures "<Team> vs|at <Team> DD.MM.YYYY" (48 rows over
//     4 weeks, 0 FP — weekly skiplist mining 2026-09-07). The dotted
//     broadcast date is the anchor: "Harlow vs Harlow 1979" and
//     "Robot vs Kraken 2004" carry a bare year and stay clean.
//
// Wrestling-specific show names (Monday Night Raw, SmackDown, NXT,
// Dynamite, Collision, Rampage) are included because they're 1:1
// with WWE/AEW programming with no overlap with non-sport titles.
var sportMatcher = NewRegexpMatcher(
	`(?i)\b((NBA|NHL|NFL|MLB|MLS|WNBA|WWE|AEW|UFC|ATP|WTA|PGA|MotoGP|NASCAR|F1|Formula[\s._-]*(?:1|One)|IndyCar))\b`,
	`(?i)\b((Monday\s+Night\s+Raw|SmackDown|NXT|Dynamite|Collision|Rampage|WrestleMania|SummerSlam|Royal\s+Rumble|Survivor\s+Series))\b`,
	`(?i)\b((Premier[\s._-]+League|Champions[\s._-]+League|Europa[\s._-]+League|La[\s._-]+Liga|Bundesliga|Serie[\s._-]+A|Ligue[\s._-]+1|World[\s._-]+Cup|FIFA|UEFA|UEFA[\s._-]+Euro|Euro[\s._-]*20\d{2}|Copa[\s._-]+Am[eé]rica|African[\s._-]+Cup|Stanley[\s._-]+Cup|Super[\s._-]+Bowl|Eurocup|Euroleague|IPL[\s._-]*20\d{2}|Royal[\s._-]+Challengers|Knight[\s._-]+Riders|Mumbai[\s._-]+Indians|Chennai[\s._-]+Super[\s._-]+Kings|Sunrisers[\s._-]+Hyderabad|Delhi[\s._-]+Capitals|Punjab[\s._-]+Kings|Rajasthan[\s._-]+Royals|Gujarat[\s._-]+Titans|Lucknow[\s._-]+Super))\b`,
	// Football fixtures — see group 4 above. Team names are 3-29 chars
	// of letters / spaces / apostrophes on each side of the verb so a
	// stray "at" inside a long sentence can't bridge two unrelated
	// phrases into a match.
	`(?i)\b(([a-z][a-z\s']{2,28}\s(?:vs|at)\s[a-z][a-z\s']{2,28}\s\d{2}\.\d{2}\.\d{4}))\b`,
	// Cycling grand tours — "109th Giro d'Italia 2026 Stage 05" /
	// "Tour de France 2024" / "Vuelta a España". The apostrophe in
	// "d'Italia" is `['\x{2019}]?` so both ASCII and Unicode curly
	// quotes match. Inter-token separator is `[\s.\-]+` (not bare
	// `\s+`) so the hyphenated torrent shape "giro-d'italia-stage-
	// NN-highlights" matches too — weekly skip-list mining 2026-05-18
	// caught 8 such leaks slipping past the whitespace-only form.
	`(?i)\b((Giro[\s.\-]+d['\x{2019}]?Italia|Tour[\s.\-]+de[\s.\-]+France|Vuelta[\s.\-]+a[\s.\-]+Espa(?:ñ|n)a))\b`,
	`(?i)((?:^|[^а-яА-Я])(НХЛ|КХЛ|РФПЛ|РПЛ|хоккей|футбол|баскетбол|теннис|биатлон|формула[\s\-]*1|велогонк[а-я]+|велотур))`,
	// rgfootball releaser tag — RU football broadcast rips (weekly
	// skiplist mining 2026-08-03).
	`(?i)\b((rgfootball(?:\.net)?))\b`,
)

// courseMatcher detects FieldTypeCourse — pirated-course / tutorial /
// e-learning content that has nothing useful to retrieve from
// TMDB/OMDB/KPU. Downstream enrichment skips both AI fallback and
// path-title fallback when this flag fires.
//
// Six pattern groups, all high-confidence:
//
//  1. Mainstream e-learning platforms ("Udemy", "Coursera",
//     "Pluralsight", "MasterClass", ...). These names are
//     essentially never used as movie / TV titles.
//  2. Pirate-aggregator bracket prefixes that pirate-course
//     torrents universally carry — "[FreeCourseSite.com]",
//     "[TutsNode]", "[DevCourseWeb]", etc. The bracket-with-domain
//     shape itself is the marker, paired with one of the known
//     aggregator domains.
//  3. Bracketless aggregator suffix — "-Paracourse.webm" filename
//     convention used by some course-rip aggregators (the bracket
//     shape is absent, the marker is the brand name attached as a
//     file-name suffix).
//  4. ".courses" TLD — Russian / niche course platforms
//     ("karpov.courses", "geekbrains.courses"). Treating the TLD
//     itself as the marker covers future-proof additions without
//     maintaining a brand list.
//  5. Game DLC tutorials and storefront-rip indicators — game
//     vendor-rip releases ("Ubisoft.Connect.Rip", "GOG.Rip",
//     "Steam.Rip") or DLC-tutorial file conventions
//     ("DLC_AbilityTutorial_..."). Per-user request, these are
//     treated as courses since they are interactive-software
//     tutorials with no movie/TV metadata.
//  6. The Teaching Company / The Great Courses (18 rows, 0 FP —
//     weekly skiplist mining 2026-09-07). Anchored forms ONLY: the
//     dash-prefixed "TTC - <course>" / "TTC-Video-<course>", the
//     "TGC_NNNN_LectNN" lecture filenames and the spelled-out brand.
//     Bare "TTC" as a word is never a marker (Toronto Transit
//     Commission documentaries, "TTC 2019"). Note the parser rewrites
//     `_` to a space before matching, so the lecture form is
//     `[\s_]`-separated here.
var courseMatcher = NewRegexpMatcher(
	`(?i)\b((udemy|coursera|pluralsight|udacity|skillshare|linkedin\s*learning|lynda\.com|edx\.org|teamtreehouse|frontendmasters|datacamp|codecademy|egghead\.io|tutsplus|packt|oreilly|safari\s*books|master[\s.-]?class|medcurso|paracourse|gnomon[\s.-]?(?:workshop|school|series|bob[\s.-]?kato|drawing|tutorial|cgi|vfx|3d)|gnomonbobkato\w*|cerebellum[\s.-]?(?:academy|btr|tnd)?|slerm[\s.-]?(?:io|courses?)?|bc-[a-z]+course|metal[\s.-]?method|rachana[\s.-]?ranade|doublejump[\s.-]?academy|gumroad|mixwiththemasters|io[\s.-]+music[\s.-]+academy|john[\s.-]?danaher|master[\s.-]?toddy|chael[\s.-]?sonnen|henry[\s.-]?akins|evenant|flux[\s.-]?academy|zerotomastery|ross[\s.-]?jeffries|rsd[\s.-](?:julien|max|tyler|luke)))\b`,
	`(?i)(\[\s*(freecoursesite|freecoursesonline|fcsnew|tutsnode|devcourseweb|webtooltip|freecourselab|freeallcourse|coursehunters|coursedrive|tutslet|udemyking|freetutorials|gigacourse|getfreecourses|freecoursenet)\.[a-z]{2,4}\s*\])`,
	`(?i)\b([a-z0-9-]+\.(courses))\b`,
	`(?i)\b((dlc[\s_]+\w*tutorial|ubisoft[\s.]?connect[\s.]?rip|steam[\s.-]?rip|gog[\s.-]?rip|epic[\s.-]?games[\s.-]?rip))\b`,
	`(?i)((видео[\s_-]?(?:курс|школа|урок)))`,
	`(?i)\b((ttc[\s._-]*[-–]|the\s+great\s+courses(?:\s+plus)?))`,
	`(?i)\b((tgc[\s_]\d{3,5}[\s_]lect\d+))\b`,
)

var parser = NewCompoundParser([]Parser{
	// Run FIRST so Adult detection sees the unmolested input. Transient
	// so its matched spans don't truncate Title downstream — see
	// "Bang My Tranny Ass" trace in parser.go/Match.Transient.
	NewTransientFieldParser(FieldTypeAdult, adultMatcher, nil),
	// Sport — same transient flag-only treatment. services/enrich does
	// not search a torrent with broadcasts (NBA/NHL/UFC/WWE etc.).
	NewTransientFieldParser(FieldTypeSport, sportMatcher, nil),
	// Course — same transient flag for educational content, same use:
	// Udemy/Coursera/pirate-aggregator releases.
	NewTransientFieldParser(FieldTypeCourse, courseMatcher, nil),
	NewCompoundParser(fieldParsers.ToParserSlice()),
	// Swallow stray separator characters into the adjacent consumed
	// spans so the gaps between non-transient matches stop being
	// "first available subrange" candidates for the greedy Title
	// regex. Without this, "angelslove.26.05.10.chanel.x..." → Title=""
	// because Title's `[^\[\(\{]*` match returned a one-byte "." gap.
	NewSeparatorExpander(),
	NewScopeParser(NewRegexpMatcher(`((.*))`), NewCompoundParser([]Parser{
		NewFieldParser(FieldTypeExtraTitle, NewRegexpMatcher(`(\[([^\)]+)\])`), titleTransformer),
		NewFieldParser(FieldTypeTitle, NewRegexpMatcher(`(([^\[\(\{]*))`), titleTransformer),
	})),
	NewFieldParser(FieldTypeGroup, NewRegexpMatcher(
		// Dotted-format release group with INTERNAL dash. Two real torrents
		// ("Узелок.2025" and "Медная стрела.2025" here)
		// — Russian "Files-x" group ships every file as
		// "<NN>. Title.Year.Quality.Files-x.<ext>". The default
		// dash-prefix regex below splits on the internal dash and
		// captures only "x", losing the "Files-" prefix.
		//
		// Anchored to "Files-" specifically rather than a generic
		// `\.(\w+-\w+)\.<ext>` because the generic form would false-fire
		// on quality tags ("WEB-DL.mkv" → group="WEB-DL") and codec tags
		// ("H264-GRP" — though that one is dash-prefix not dotted, the
		// risk of overlap is real). Extend the alternation in this
		// regex with new known-dash-internal release-group prefixes as
		// they appear.
		`(?i)(\.((?:Files)-[a-zA-Z0-9]+))(?:\.[a-z0-9]{2,4})?$`,
		`\b(- ?([^-]+(?:-={[^-]+-?$)?))$`,
		// Space-dash-space form: "H264 - GRPX", "2014 - GRPX". The
		// existing `\b-` anchor fails when the dash has whitespace on
		// BOTH sides (no word/non-word transition AT the dash). Captured
		// group is restricted to a single token (no internal space) so
		// episode-title forms like "Kazeshima 20 - Paper Kite Haru" do
		// NOT spill into Group — multi-word trailing chunks belong in
		// Title/Extra, not the release-group field.
		` (- +([^-\s\[\]\{\}\(\)]+))$`,
	), nil),
	// LAST in the chain — collects any bytes no prior parser claimed
	// into FieldTypeExtra. Transient match so it doesn't affect any
	// downstream getAvailable (there are no downstream parsers, but
	// keeping the field span-neutral matches its semantic role: a
	// summary of leftovers, not a span-claim of its own).
	NewExtraExtractor(),
})

// Parse breaks up the given filename in TorrentInfo
func Parse(tor *TorrentInfo, filename string) (*TorrentInfo, error) {
	cleanName := strings.Replace(filename, "_", " ", -1)

	ms, err := parser.Parse(cleanName, Matches{})
	if err != nil {
		return nil, err
	}

	adultBefore := tor.Adult // Map only sets fields: a caller's flag stays
	tor.Map(ms)
	if tor.Adult && !adultBefore {
		tor.Adult = adultOutsideReleaseTags(cleanName, ms)
	}

	// Promote `[<adult-studio>]` from Website to Studio. The Website
	// parser at line 64 is permissive — it claims ANY `[...]` prefix —
	// so adult releases like "[RKPrime] Megan Rain - ..." land in
	// Website even though "RKPrime" is a known studio. Without this
	// fixup the studio info is in the wrong field for downstream filters.
	if tor.Studio == "" && tor.Website != "" {
		if adultStudioRe.MatchString(tor.Website) {
			tor.Studio = tor.Website
			tor.Website = ""
		}
	}

	// Year-from-Date back-fill. When a scene date is extracted (almost
	// always from adult/dated releases — see FieldTypeDate above) and
	// no explicit 4-digit year survives in the filename, copy the
	// year component over so downstream metadata lookups still have
	// a year filter. Examples:
	//   "Blacked.18.03.21.Lana.Rhoades"   → Date=2018-03-21, Year=2018
	//   "Studio - Title (27.02.2026) rq"  → Date=2026-02-27, Year=2026
	// Date span has already consumed the surrounding 4-digit year
	// (when the source carried one), so this branch fires for the
	// YY-prefix form too.
	if tor.Year == 0 && len(tor.Date) >= 4 {
		if y, err := strconv.Atoi(tor.Date[:4]); err == nil {
			tor.Year = y
		}
	}

	return tor, nil
}

// adultOutsideReleaseTags reports whether some adultMatcher hit in name
// lies outside the two places where a mainstream release carries such
// words (2026-12-20, docs/adult_classification.md has the numbers):
//
//   - R1, the episode title: a hit that starts at or after the end of the
//     season/episode marker, when the name has one contiguous marker
//     (S01E02, 1x05, S01.E01) and a title before it
//     ("Show.Name.S04E17.<episode title>"). Without the title in front
//     the words are the scene name itself ("S01E13.<scene>"), without a
//     season it is a numbered clip. A season and an episode match apart
//     from each other are loose hits on a date or a hash ("3 E", ".02.2026")
//     in adult names, not a marker, and cleared a listed studio behind them.
//     A scene date in front of the marker makes it a scene release
//     ("<Studio>.YY.MM.DD.<names>.<series>.Season.2.Episode.10.<scene>.XXX"),
//     whose marker is part of the scene name; a mainstream air date
//     follows the marker ("<Show> - S10E22 - 2005-02-16 - <guest>").
//   - R2, 中文字幕 ("Chinese subtitles") in a name with a resolution or
//     source tag: the note every mainstream CN release carries. Alone or
//     after a JAV code ("PPPD-350-中文字幕") it stays a marker, and so in
//     a name with a scene date: "[中文字幕]<Studio>.YY.MM.DD.<names>.4k" is
//     a scene release with CN subtitles.
//
// Every pattern and every occurrence is evaluated again: adultMatcher
// records only the first pattern that matches, so for "Show Name Brazzers
// S01E01 Stepmom" it keeps the keyword in the episode title and would
// lose the studio in front of the marker.
func adultOutsideReleaseTags(name string, ms Matches) bool {
	var season, episode, date *Match
	var hasRelease bool
	titleStart := -1
	for _, m := range ms {
		if m.Transient {
			continue
		}
		switch m.FieldType {
		case FieldTypeSeason:
			season = m
		case FieldTypeEpisode:
			episode = m
		case FieldTypeTitle:
			titleStart = m.Start
		case FieldTypeResolution, FieldTypeQuality:
			hasRelease = true
		case FieldTypeDate:
			date = m
		}
	}
	tailFrom := len(name) + 1 // no hit starts here: R1 off
	// SeparatorExpander has grown the season span over the separator, so
	// a contiguous episode starts inside it or right at its end.
	if season != nil && episode != nil &&
		episode.Start >= season.Start && episode.Start <= season.End &&
		titleStart >= 0 && titleStart < season.Start &&
		(date == nil || date.Start > season.Start) {
		tailFrom = max(season.End, episode.End)
	}
	zhNote := hasRelease && date == nil && strings.Contains(name, "中文字幕")
	if tailFrom > len(name) && !zhNote {
		return true
	}
	for _, re := range adultMatcher.reArr {
		// Group 2 is the marker word in every pattern; group 1 of the
		// Cyrillic one also holds the non-letter guard in front of it.
		for _, ix := range re.FindAllStringSubmatchIndex(name, -1) {
			if ix[4] >= tailFrom || (zhNote && name[ix[4]:ix[5]] == "中文字幕") {
				continue
			}
			return true
		}
	}
	return false
}

func GetFieldParser(fielType FieldType) *FieldParser {
	for _, p := range fieldParsers {
		if p.FieldType == fielType {
			return p
		}
	}
	return nil
}

var ordinalTransformer = NewMapTransformer(map[string]string{
	"first": "1", "second": "2", "third": "3", "fourth": "4", "fifth": "5",
	"sixth": "6", "seventh": "7", "eighth": "8", "ninth": "9", "tenth": "10",
})

// seasonWordGuard checks the Season arms' match against two regexes,
// each of which places a match by where its group 1 starts.
//
// filmSeasonRe: a season word between a title and a year names a film,
// "Quiet.Season.2.2008.1080p", "Quiet Season 3 (2010)", "Quiet.Season.3
// .XviD.2010" (the one with a tag between, a film linked in prod), and
// no arm reads a season then. What it costs on the replay corpora
// (2026-12-21): 4 series packs, 74 rows, named "<Show> Season 1
// (2002-2003)" or "... Season 3 (2018)", whose files carry no season of
// their own keep main's season 0.
//
// episodeAfterSeasonRe: in "1 сезон 4 серия", "1. Sezon 18. Bölüm",
// "(8.sezon.14.seriya.iz.24)" the number after the season word is the
// episode, numbered in front of its own word, so the next arm reads
// the number in front of the season word. "Сезон 1. Серия 10" numbers
// the episode after its word and keeps season 1. On the replay corpora
// (2026-12-21) the guard moves the season of 114 rows of 5 resources
// off the episode number the word arm took (main read no season there);
// with the arm for the number in front, 140 rows of 7 resources change
// season, the "4 Season" folders among them.
type seasonWordGuard struct{ *RegexpMatcher }

var (
	filmSeasonRe         = regexp.MustCompile(`(?i)[\p{L}\p{N}][\s.]+((?:season|series)[\s.]+[0-9]{1,2})(?:[\s.]+(?:xvid|divx|dvdrip|bdrip|cam|hdrip|webrip|web-?dl|[0-9]{3,4}p))*[\s.]*[\[(]?(?:19|20)[0-9]{2}(?:[^0-9]|$)`)
	episodeAfterSeasonRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])((?:seasons?|series|` + seasonWordAlternation + `)(?:\s+|[.-])?[0-9]{1,2})\.?[\s._]+(?:` + episodeWordAfterNumberAlternation + `)(?:$|[^\p{L}\p{N}][\s._]*(?:$|[^\s._0-9]|[0-9]{4}))`)
)

func (g *seasonWordGuard) Match(ftype FieldType, input string, matches Matches) (*Match, error) {
	for _, re := range g.reArr {
		m := g.matchRe(ftype, re, input, matches)
		switch {
		case m == nil || startsAt(episodeAfterSeasonRe, input, m.Start):
		case startsAt(filmSeasonRe, input, m.Start):
			return nil, nil
		default:
			return m, nil
		}
	}
	return nil, nil
}

// episodeGuard refuses "<text> [NN]" where the number is not an episode's:
// after a release tag it is the group's ("<Film> 2014 1080p BluRay [981]", 13
// films of 42,345 torrents), beside the year a film's place in a collection,
// and "[720]" in a name without a resolution is one. After a "]" the number
// stays an episode ("[Grp][1080p][<Show>][05]"). Nor is the 265 of a second
// codec tag ("[HEVC x265]") one, but in "1x265", or a 20xx beside a dash
// ("<Film> 2049 - Extended"), but at the start. The next arms are tried.
//
// Known miss: "<Show> (2004) [01] [Grp]" loses its episode to the year. Neither
// it nor the collection was in those torrents, the year on either side.
type episodeGuard struct{ *RegexpMatcher }

var (
	bareBracketRe = regexp.MustCompile(`^\[([0-9]{2,3})(?:v[0-9])?\]$`)
	codecRe       = regexp.MustCompile(`^[xX]26[45]`)
	dashYearRe    = regexp.MustCompile(`^(?:-\s+20[0-9]{2}|20[0-9]{2}[\s.]+-)$`)
)

func (g *episodeGuard) Match(ftype FieldType, input string, matches Matches) (*Match, error) {
	for _, re := range g.reArr {
		if m := g.matchRe(ftype, re, input, matches); m != nil && !filmNumber(input, m, matches) {
			return m, nil
		}
	}
	return nil, nil
}

func filmNumber(input string, m *Match, matches Matches) bool {
	if m.Start > 0 && (dashYearRe.MatchString(m.Raw) || codecRe.MatchString(m.Raw) && !unicode.IsDigit(rune(input[m.Start-1]))) {
		return true
	}
	before := strings.TrimRight(input[:m.Start], " ")
	if !bareBracketRe.MatchString(m.Raw) || strings.HasSuffix(before, "]") {
		return false
	}
	height := slices.Contains([]string{"240", "360", "480", "540", "576", "720"}, m.Content)
	for _, t := range matches {
		if t.FieldType == FieldTypeResolution {
			height = false
		}
		// Spans may overlap: a sport or adult word's takes the "]" before it.
		if lo, hi := min(t.End, m.End), max(t.Start, m.Start); t.FieldType == FieldTypeYear && lo <= hi && strings.Trim(input[lo:hi], "()[]-, ") == "" {
			return true
		}
		if t.End > m.Start {
			continue
		}
		switch t.FieldType {
		case FieldTypeResolution, FieldTypeQuality, FieldTypeCodec, FieldTypeAudio:
			return true
		}
	}
	return height
}

func startsAt(re *regexp.Regexp, input string, start int) bool {
	for _, ix := range re.FindAllStringSubmatchIndex(input, -1) {
		if ix[2] == start {
			return true
		}
	}
	return false
}
