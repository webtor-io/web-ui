package enrich

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/webtor-io/web-ui/models"
)

// An unpacked disc is one work cut into streams: "/<Film> 1995/BDMV/STREAM/
// 00001.m2ts", "/<Film>/VIDEO_TS/VTS_01_1.VOB". Its files and its own folders
// name nothing, the folder above them does. Numbers: docs/ai_enrichment.md,
// "Discs".

var (
	discDirRe = regexp.MustCompile(`(?i)^(?:BDMV|VIDEO[_ ]TS)$`)
	// discPartRe is a folder that only tells which disc of the set it is, or
	// that it is one.
	discPartRe = regexp.MustCompile(`(?i)^(?:` +
		`(?:dis[ck]o?|dvd|cd|bd|blu-?ray|диск|d|vol(?:ume)?|set)?[ ._-]*(?:[0-9]{0,2}|[0-9][ _]?of[ _]?[0-9])` +
		`|(?:dis[ck]|dvd)[ ._-]*(?:one|two|three)|(?:full|bonus|blu-?ray|bd)?[ ._-]?(?:dis[ck]|dvd)` +
		`|bonus|бонус|фильм|main ?movie|side ?[ab]|avchd|dvd[ _-]?[59](?:[ _-](?:pal|ntsc))?` +
		`|(?:u?hd)?bd[ _-]?(?:rom|iso)?[ ._-]*[0-9]{0,2}|(?:bd|dvd)[ _-]?video` +
		`|(?:(?:480|576|720|1080|2160)[ip]|uhd|4k)(?:[ ._-]?bonus)?)$`)
	// discNamedRe is a file put into a disc's folder under a name of its own.
	discNamedRe = regexp.MustCompile(`(?i)(?:^|[^0-9])(?:19|20)[0-9]{2}(?:[^0-9]|$)` +
		`|(?:^|[^a-z])(?:s[0-9]{1,2}[ ._-]?)?(?:ep?|episode)[ ._-]?[0-9]|(?:^|[^0-9])[0-9]{1,2}x[0-9]{2}(?:[^0-9]|$)`)
	discBonusRe = regexp.MustCompile(`(?i)[/ ._(-](?:extras?|bonus)[^/]*/`)
	// discTailRe is what stands behind the film's name in a folder: "DVD5 by
	// <who>", "BDRemux HDCLUB", "2xDVD-9 Custom", "Disc 1". "PAL" is a word too:
	// in capitals and last.
	discTailRe = regexp.MustCompile(`(?i)[\s+-]+(?:` +
		`(?:[0-9]{1,2} ?[xх] ?)?(?:bd[ -]?)?(?:remux|dvd ?[0-9]{0,2})|blu-?ray|bdrip[0-9]+p?|bd|u?hd|hdclub|criterion` +
		`|(?:cd|dis[ck]o?) ?[0-9]{1,2}|(?-i:PAL|NTSC)(?:\s+dvd.*)?$)(?:[^\p{L}\p{N}].*)?$`)
	discLeadRe = regexp.MustCompile(`(?i)^(?:(?:dvd|bd|dis[ck]o?) ?[0-9]{1,2}|dvd)[\s-]+`)
	// "The Criterion Collection", but not "<Film>, The DVD5".
	cutArticleRe = regexp.MustCompile(`(?i)(?:^|[^,] )the$`)
	// "2016BD-DVD9".
	gluedYearRe = regexp.MustCompile(`((?:19|20)[0-9]{2})BD`)
	// streamNameRe is a file name that says nothing.
	streamNameRe = regexp.MustCompile(`(?i)^(?:[0-9]+|VTS_[0-9]{2}_[0-9]|VIDEO_TS)\.[^.]+$`)
	// Not "_0", a menu.
	dvdPartRe = regexp.MustCompile(`(?i)_[1-9]\.vob$`)
)

// discFolder returns the folder that names the disc the file is a stream of:
// "/<Film> 1995", and for "/<Show> S01/Disc 2/BDMV/…" "/<Show> S01". The root
// is passed over only when it names nothing at all ("/VIDEO_TS", "/Movies").
func discFolder(p string) (string, bool) {
	disc := models.DiscOf(p)
	if disc == "" || discNamedRe.MatchString(path.Base(p)) {
		return "", false
	}
	dir := disc[:strings.LastIndex(disc, "/")]
	for dir != "" {
		i := strings.LastIndex(dir, "/")
		name := dir[i+1:]
		if !discDirRe.MatchString(name) && !isContainerFolderName(name, false) && (i <= 0 || !discPartRe.MatchString(name)) {
			break
		}
		dir = dir[:max(i, 0)]
	}
	return dir, true
}

// streamDisc returns the folder of the disc the file is a nameless stream of,
// "/<Show>/Vol.1", and the one that names the disc, "/<Show>". Both are empty
// for any other file, and for a disc nothing names.
func streamDisc(p string) (own, named string) {
	named, _ = discFolder(p)
	if named == "" || !streamNameRe.MatchString(path.Base(p)) {
		return "", ""
	}
	own = path.Dir(models.DiscOf(p) + "x")
	for discDirRe.MatchString(path.Base(own)) {
		own = path.Dir(own)
	}
	return own, named
}

// discTitle returns the title of a disc's folder without what tells the disc,
// the title as it is when nothing else is left: "Disc 2 - Bonus DVD".
func discTitle(s string) string {
	t := discTailRe.ReplaceAllString(discLeadRe.ReplaceAllString(s, ""), "")
	if discPartRe.MatchString(t) || isContainerFolderName(t, false) || cutArticleRe.MatchString(t) {
		return s
	}
	return t
}

// discFiles returns the list with the main titles only of its discs, the rows of
// a series, and with one file for all the discs a folder names, a film's. A
// title is a stream, or a DVD's "VTS_01_1", "VTS_01_2", …; a main one is at
// least half as large as the largest of its disc. A film is the largest of the
// first disc, a bonus one aside.
//
// Every stream used to be a file of its own: a film's disc was a pack of a
// hundred "films", or past a hundred no film at all (titlesWithoutYears), and
// a collection of remuxes, each a "00000.m2ts", one title over many files.
func discFiles(infos []*TorrentInfo) (titles, works []*TorrentInfo) {
	bonus := func(ti *TorrentInfo) int { return len(discBonusRe.FindString(ti.PathStr)) }
	byPath := slices.SortedStableFunc(slices.Values(infos), func(a, b *TorrentInfo) int {
		return cmp.Or(min(bonus(a), 1)-min(bonus(b), 1), strings.Compare(a.PathStr, b.PathStr))
	})
	titleOf := func(ti *TorrentInfo) string { return dvdPartRe.ReplaceAllString(ti.PathStr, "") }
	// Of a title; of the largest title of a disc and of all a folder names. A
	// float: whoever makes the torrent declares the sizes.
	size, discSize, folderSize := map[string]float64{}, map[string]float64{}, map[string]float64{}
	folders := map[*TorrentInfo]string{}
	for _, ti := range byPath {
		folder, ok := discFolder(ti.PathStr)
		if !ok {
			continue
		}
		// "<Film> Disc 1" and "<Film> Disc 2" are one folder's. "<Film> - 1"
		// and "<Film> - 2" are not: dropSharedFolderEpisodes took the number.
		if ti.episodeFolder != folder+"/" {
			folder = fmt.Sprint(path.Dir(folder), "/", ti.Title, ti.Year, ti.Season, ti.Episode)
		}
		t, disc := titleOf(ti), models.DiscOf(ti.PathStr)
		folders[ti] = folder
		size[t] += float64(max(ti.ListItem.Size, 0))
		discSize[disc] = max(discSize[disc], size[t])
		folderSize[folder] = max(folderSize[folder], size[t])
	}
	main, work, done := map[*TorrentInfo]bool{}, map[*TorrentInfo]bool{}, map[string]bool{}
	for _, ti := range byPath {
		folder, ok := folders[ti]
		t, disc := titleOf(ti), models.DiscOf(ti.PathStr)
		if !ok {
			continue
		}
		main[ti] = size[t] >= discSize[disc]/2
		if !done[folder] && size[t] == discSize[disc] && size[t] >= folderSize[folder]/2 {
			work[ti], done[folder] = true, true
		}
	}
	for _, ti := range infos {
		_, ok := folders[ti]
		if !ok || main[ti] {
			titles = append(titles, ti)
		}
		if !ok || work[ti] {
			works = append(works, ti)
		}
	}
	return titles, works
}

// earlierOf returns the entries the file was linked to before: its own, and for
// a disc's file those of the other streams, each of which had a row.
func earlierOf(films map[string]*models.VideoMetadata, p string) []*models.VideoMetadata {
	paths := []string{p}
	if folder, ok := discFolder(p); ok {
		for _, q := range slices.Sorted(maps.Keys(films)) {
			if !strings.HasPrefix(q, folder+"/") {
				continue
			}
			if f, ok := discFolder(q); ok && f == folder {
				paths = append(paths, q)
			}
		}
	}
	var out []*models.VideoMetadata
	for _, q := range paths {
		md := films[q]
		if md != nil && !slices.ContainsFunc(out, func(o *models.VideoMetadata) bool { return o.VideoID == md.VideoID }) {
			out = append(out, md)
		}
	}
	return out
}
