package parsetorrentname

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

var updateGoldenFiles = flag.Bool("update", false, "update golden files in testdata/")

// goldenFixture is the on-disk shape of each testdata/golden_file_*.json
// fixture: the original filename to feed Parse, plus the expected
// TorrentInfo result. Storing both in the same file makes each fixture
// self-describing — no need to cross-reference an index-keyed slice of
// inputs to see what produced a given golden output.
//
// To add a new test case: drop a new file into testdata/ with the
// `input` field filled and `want` empty, then `go test -update` —
// the runner re-parses each fixture's input and writes the result
// into want.
type goldenFixture struct {
	Input string      `json:"input"`
	Want  TorrentInfo `json:"want"`
}

func TestParser(t *testing.T) {
	matches, err := filepath.Glob("testdata/golden_file_*.json")
	if err != nil {
		t.Fatalf("glob testdata: %v", err)
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		t.Fatal("no golden fixtures found in testdata/")
	}

	for _, path := range matches {
		path := path
		name := filepath.Base(path)
		name = name[:len(name)-len(filepath.Ext(name))]
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			var fx goldenFixture
			if err := json.Unmarshal(data, &fx); err != nil {
				t.Fatalf("unmarshal %s: %v", path, err)
			}
			if fx.Input == "" {
				t.Fatalf("%s: missing or empty `input` field", path)
			}

			got, err := Parse(&TorrentInfo{}, fx.Input)
			if err != nil {
				t.Fatalf("Parse(%q): %v", fx.Input, err)
			}

			if *updateGoldenFiles {
				fx.Want = *got
				buf, err := json.MarshalIndent(&fx, "", "  ")
				if err != nil {
					t.Fatalf("marshal %s: %v", path, err)
				}
				if err := os.WriteFile(path, buf, 0644); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				return
			}

			if !reflect.DeepEqual(*got, fx.Want) {
				t.Fatalf("%s\ninput: %q\nwant:\n  %+v\ngot:\n  %+v",
					path, fx.Input, fx.Want, *got)
			}
		})
	}
}

// Bare-keyword additions from skip-list mining 2026-08-17 (fuck*/cock/slut*/
// milf/tits/boobs + CJK cluster + Lethal Hardcore): each measured 0 FP over
// two weeks of ai_enrich.query. Negative rows guard the word-boundary
// behaviour on legitimate titles that contain the tokens as substrings.
func TestAdultBareKeywords(t *testing.T) {
	cases := []struct {
		name  string
		adult bool
	}{
		{"5 chechens are russian fucked a hot street babe", true},
		{"angela august worships ten inches of cock!", true},
		{"behind the scenes slutty bbws 2", true},
		{"aries adore depressed milf needs bbc for motivation", true},
		{"25 sexiest boobs ever cd1", true},
		{"anissa kate are my tits distracting you", true},
		{"LethalHardcore.26.08.01.Some.Scene.1080p", true},
		{"某某巨乳女神4K合集", true},
		{"素人自慰配信 2026", true},
		{"极品性爱视频合集", true},
		{"巨大肉棒中出特辑", true},
		{"ASMR 耳舐め 2026", true},
		// Substring guards: cock/tit/boob inside ordinary words must not fire.
		{"Cocktail.Harbor.1988.1080p.BluRay", false},
		{"Peacock.Orchard.S01E01.720p", false},
		{"Titanium.Orchard.1997.2160p", false},
		{"Boobook.Garden.S02.Cartoon.WEBRip", false},
		{"Milford.Glass.Orchard.2018", false},
		// Standalone-token guards (review 2026-08-18): mainstream releases
		// where the bare word IS the token — the reason fuck*/cock left the
		// single-hit tier and slut* narrowed to sluts?/slutty.
		{"SVT.Slutspel.2026.S01E01.1080p.WEB", false},      // Swedish "playoffs"
		{"Slutet.vid.Havet.2020.SWEDiSH.1080p.WEB", false}, // Swedish "the end"
		{"Fucking.Norrvik.1998.1080p.BluRay", false},       // Swedish town name
		{"Zero.Fucks.Left.2021.1080p.WEB", false},          // idiom as a title
		{"Glass.Orchard.A.Cock.and.Bull.Tale.2005.720p", false},
		{"Cock.and.Hen.2022.Stage.Play.1080p", false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
	}
}

// Weekly skiplist mining 2026-09-07. Every positive row below is a shape
// that leaked into ai_enrich.query for at least a week with 0 false
// positives in window; the negative rows are the mainstream titles the
// anchoring was designed around.
func TestSkiplist20260907Course(t *testing.T) {
	cases := []struct {
		name   string
		course bool
	}{
		// The Teaching Company / The Great Courses — anchored forms only.
		{"TTC - A History of Hitler's Empire (2nd Ed), Medbay", true},
		{"TTC-Video-The-Theory-of-Everything", true},
		{"TGC_9373_Lect30_Building_Vocabulary", true},
		{"The Great Courses Plus - The Great Tours Civil War", true},
		{"The Great Courses - Understanding Calculus", true},
		// Bare "TTC" as a word (no dash form) must stay clean.
		{"TTC 2019 Documentary", false},
		{"TTC.2019.1080p.WEB", false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Course != c.course {
			t.Errorf("%q: Course = %v, want %v", c.name, ti.Course, c.course)
		}
	}
}

func TestSkiplist20260907Sport(t *testing.T) {
	cases := []struct {
		name  string
		sport bool
	}{
		// Football fixtures "<Team> vs|at <Team> DD.MM.YYYY".
		{"Real Betis vs Real Madrid 04.09.2026.mkv", true},
		{"Internazionale vs Napoli 05.09.2026", true},
		{"Nottingham Forest at Man City 30.08.2026.mkv", true},
		// Dotted / hyphenated separators in multi-word competition names.
		{"Premier.League.2026.Arsenal.v.Chelsea", true},
		{"Formula.1.2026.Round.01.Australian.GP", true},
		{"Formula-One-2026-Bahrain", true},
		{"Euro.2028.Qualifiers", true},
		{"Champions_League_2026_Final", true},
		// "vs" without the dotted fixture date is a film, not a match.
		{"Harlow vs Harlow 1979", false},
		{"Robot vs Kraken 2004", false},
		{"Teddy.vs.Mason.2003.1080p", false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Sport != c.sport {
			t.Errorf("%q: Sport = %v, want %v", c.name, ti.Sport, c.sport)
		}
	}
}

func TestSkiplist20260907AdultStudios(t *testing.T) {
	cases := []struct {
		name   string
		adult  bool
		studio string
	}{
		{"brazzersexxtra.26.09.01.jane.doe.some.scene", true, "brazzersexxtra"},
		{"BrazzersExxtra.26.09.01.Jane.Doe.1080p", true, "BrazzersExxtra"},
		// Existing bare form keeps matching after the optional suffix.
		{"Brazzers.26.09.01.Jane.Doe", true, "Brazzers"},
		{"myfriendshotmom.jane.doe", true, "myfriendshotmom"},
		{"MyFriendsHotMom.26.08.30.Jane.Doe.XXX.1080p", true, "MyFriendsHotMom"},
		{"Hidden-Zone.Locker.Room.HZ1234", true, "Hidden-Zone"},
		{"hidden zone 2026 collection", true, "hidden zone"},
		{"sxyprn some clip 2026", true, "sxyprn"},
		{"nsxyprn some clip 2026", true, "nsxyprn"},
		{"sorefordays.26.09.01.scene", true, "sorefordays"},
		{"nyap2p.com collection", true, "nyap2p"},
		// Substring guards.
		{"The.Hidden.Orchard.1958.Criterion", false, ""},
		{"Lantern.Zone.S01E01.1959", false, ""},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
		if ti.Studio != c.studio {
			t.Errorf("%q: Studio = %q, want %q", c.name, ti.Studio, c.studio)
		}
	}
}

// Studios of torrents that were not recognised as adult in the week before
// 2026-12-23, and so went to the title search and the AI judge.
func TestAdultStudios20261223(t *testing.T) {
	for _, c := range []struct {
		name  string
		adult bool
	}{
		{"Some.Scene.2026.21.Sextury.WEB-DL.1080p", true},
		{"21Sextury - Some Scene 2026", true},
		{"Private Gold 12 Some Scene (2001) DVDRip", true},
		{"Private.Specials.30.2010.DVDRip", true},
		{"Some Scene (Elegant Angel) 2014 WEB-DL", true},
		{"ElegantAngel.Some.Scene.2014", true},
		{"Reality.Junkies.Some.Scene.2015.WEBRip", true},
		{"Some.Scene.2016.Devils.Film.WEB-DL", true},
		{"NewSensations.Some.Scene.2020", true},
		{"AdultTime.Some.Scene.2022", true},
		{"Some.Scene.2022.Adult.Time.1080p", true},
		// Ordinary names with the same words.
		{"New Sensations in Sound 1956", false},
		{"Harbour Lamps (Young Adult Time Travel) 2019", false},
		{"The.Devils.Filmmaker.2001.DVDRip", false},
		{"The Devils Film Diary 1971", false},
		{"Private Harbour 2003 DVDRip", false},
		{"Private.Goldberg.2009.WEB-DL", false},
		{"The.Elegant.Angels.1998", false},
		{"Reality.2023.1080p.WEB-DL", false},
		{"21.2008.1080p.BluRay", false},
	} {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
	}
}

// The file names of one network's sites, their "s01" no season.
func TestAdultNetworkFileNames(t *testing.T) {
	for name, adult := range map[string]bool{
		"LowTideWalk_s01_AnnaQuill_BenWharf_1080p.mp4":             true,
		"LowTideWalk2_s03_Anna_BenWharf_CaraLantern3_720p.mp4":     true,
		"LowTideWalk_s01_AnnaQuill_BenWharf_2160p_x264.mp4":        true,
		"LowTideWalk_s01_AnnaQuill_BenWharf_720p_h264.mp4":         true,
		"SaltMarrow_s01_e02_LowTide_1080p.mp4":                     false,
		"SaltMarrow_s01_1080p.mp4":                                 false,
		"SaltMarrow_s01_BluRay_1080p.mkv":                          false,
		"SaltMarrow_s01_AniLibria_WEBRip_1080p.mkv":                false,
		"SaltMarrow_s01_Rus_Eng_1080p.mkv":                         false,
		"SaltMarrow.s01.LowTide.HighTide.1080p.mkv":                false,
		"SaltMarrow_s01_LowTide_HighTide_WEB-DL_1080p-LANTERN.mkv": false,
	} {
		ti, err := Parse(&TorrentInfo{}, name)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if ti.Adult != adult {
			t.Errorf("%q: Adult = %v, want %v", name, ti.Adult, adult)
		}
	}
}

func TestAdultSiteDirectory(t *testing.T) {
	for _, c := range []struct {
		name  string
		adult bool
	}{
		{"Some Scene 3 2008 Blue.Coyote.Pictures.480p", true},
		{"BlueCoyotePictures - Some Scene", true},
		{"WickedPictures - Some Scene 2004", true},
		{"Jules.Jordan.Video.Some.Scene", true},
		{"JulesJordan.Some.Scene", true},
		{"www.xvideos.com some clip", true},
		{"TeenFidelity.Some.Scene.2019", true},
		{"[LethalHardcoreVR] Some Scene", true},
		{"BrokeStraightBoys - Some Scene", true},
		// One word only: these are ordinary names in several words.
		{"Broke Straight Boys S01E02 2014", false},
		{"Harbour Lamps Active Duty 2019", false},
		{"Harbour.Lamps.Got.Filled.2019", false},
		{"Mommys.Boy.2016", false},
		{"The Harbour Lamps and the Wicked Pictures 2007", false},
		{"Harbour Lamps as Property Sex Race and Status", false},
		{"Why We Are Hairy 2014", false},
		{"Little Asians 2011 Documentary", false},
		// Close to a name on the list.
		{"The Blue Coyote 1998", false},
		{"Gender X 2005", false},
		{"A Boy's Halfway House 1987", false},
		{"Lucas 1986 Entertainment", false},
		// A person's name, and a name that ordinary files bear.
		{"Jules Jordan - Songs for Voice and Piano 1898", false},
		{"RawAttack.anim", false},
	} {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
	}
	// The whole name goes into Studio, no part of it into Title.
	ti, err := Parse(&TorrentInfo{}, "Jules.Jordan.Video.Some.Scene")
	if err != nil || ti.Studio != "Jules Jordan Video" || ti.Title != "Some Scene" {
		t.Errorf("Studio = %q, Title = %q, %v", ti.Studio, ti.Title, err)
	}
}

func TestSkiplist20260907AdultCJK(t *testing.T) {
	cases := []struct {
		name  string
		adult bool
	}{
		{"某某少妇4K合集", true},
		{"少婦の秘密 2026", true},
		{"极品做爱视频", true},
		{"做愛實錄 2026", true},
		{"爆乳女神合集", true},
		{"美乳人妻自拍", true},
		{"口交特辑", true},
		{"人妻 2026 collection", true},
		// 偷情 is the CN release title of a mainstream 2004 drama — deliberately
		// NOT a marker.
		{"Orchard.2004.偷情.1080p.BluRay", false},
		{"偷情 Orchard 2004", false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
	}
}

// CN "visit our site for more" banners in fullwidth brackets. Without a
// Website match the leading form leaks into Title verbatim and the AI
// resolver is asked about "【更多高清电影请访问 …】Movie Name".
func TestSkiplist20260907SiteBanner(t *testing.T) {
	cases := []struct {
		name        string
		wantTitle   string
		wantWebsite string
	}{
		{"【更多高清电影请访问 www.example.com】Movie.Name.2020.1080p.mkv", "Movie Name", "更多高清电影请访问 www.example.com"},
		{"【更多资源訪問 example.com】Movie.Name.2020.1080p.mkv", "Movie Name", "更多资源訪問 example.com"},
		{"【访问 example.com 获取更多】Movie.Name.2020", "Movie Name", "访问 example.com 获取更多"},
		{"Movie.Name.2020.1080p【更多资源请访问 example.com】.mkv", "Movie Name", "更多资源请访问 example.com"},
		// Fullwidth brackets without the site-banner keywords are left
		// alone — fansub group tags are a different (existing) problem.
		{"【字幕组】Movie.Name.2020.1080p", "【字幕组】Movie Name", ""},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.wantTitle {
			t.Errorf("%q: Title = %q, want %q", c.name, ti.Title, c.wantTitle)
		}
		if ti.Website != c.wantWebsite {
			t.Errorf("%q: Website = %q, want %q", c.name, ti.Website, c.wantWebsite)
		}
	}
}

// Weekly skiplist mining 2026-10-12: two brands that reached
// ai_enrich.query without a skip flag (26 + 4 rows in the week).
func TestSkiplist20261012(t *testing.T) {
	cases := []struct {
		name          string
		adult, course bool
	}{
		{"InTheCrack - 1234 Jane", true, false},
		{"inthecrack.com.26.10.01.jane.1080p", true, false},
		{"MixWithTheMasters - Mixing Lead Vocals", false, true},
		{"mixwiththemasters.seminar.2026", false, true},
		// Word-boundary guards.
		{"Sample.Movie.inthecrackdown.2019.1080p", false, false},
		{"Sample.Movie.mixwiththemastersclass.2019", false, false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult || ti.Course != c.course {
			t.Errorf("%q: Adult, Course = %v, %v, want %v, %v", c.name, ti.Adult, ti.Course, c.adult, c.course)
		}
		if ti.Studio != "" {
			t.Errorf("%q: Studio = %q, want empty", c.name, ti.Studio)
		}
	}
}

// Weekly skiplist mining 2026-10-19 (research 133) and 2026-11-02:
// flag-only brands, so Studio stays empty.
func TestSkiplist20261106(t *testing.T) {
	cases := []struct {
		name          string
		adult, course bool
	}{
		{"Asian.Domestic.Zone.Jane.2026.mp4", true, false},
		{"JacquieEtMichelTV - Jane", true, false},
		{"XDreamsTV.26.10.01.Jane", true, false},
		{"BBCPie.26.10.01.Jane.1080p", true, false},
		{"Chaturbate jane 2026-10-01", true, false},
		{"VRBangers.26.10.01.Jane.8K", true, false},
		{"BangBus.26.10.01.Jane", true, false},
		{"PornNow - Jane", true, false},
		{"TransSensual.26.10.01.Jane", true, false},
		{"Shoplyfter.26.10.01.Jane", true, false},
		{"AbbyWinters - Jane", true, false},
		{"PacoPacoMama 100126_001", true, false},
		{"JockPack.26.10.01.John", true, false},
		{"FirstAnalQuest - Jane", true, false},
		{"FTVGirls.26.10.01.Jane", true, false},
		{"DigitalPlayground.26.10.01.Jane", true, false},
		{"Digital Playground - Jane", true, false},
		{"Girlfriends Films - Jane", true, false},
		{"GirlfriendsFilms.26.10.01.Jane", true, false},
		{"NaughtyAmericaVR.26.10.01.Jane.4K", true, false},
		{"IO Music Academy - Mixing Drums", false, true},
		{"IO.Music.Academy.Lesson.01", false, true},
		{"IO_Music_Academy_Lesson_01", false, true},
		// Word-boundary and single-word guards.
		{"Sample.Movie.chaturbaters.2019", false, false},
		{"Sample.Movie.Playground.2019.1080p", false, false},
		{"Digital.Sample.2020.1080p", false, false},
		{"Girlfriends.Abroad.S01E01.1080p", false, false},
		{"Friends.Ashore.S01E01.1080p", false, false},
		{"Sample.Films.Collection.2020", false, false},
		{"Domestic.Zone.2020", false, false},
		{"Music.Academy.2020", false, false},
		{"Radio.Music.Academy.2020", false, false},
		{"Bus.Bang.2020", false, false},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult || ti.Course != c.course {
			t.Errorf("%q: Adult, Course = %v, %v, want %v, %v", c.name, ti.Adult, ti.Course, c.adult, c.course)
		}
		if ti.Studio != "" {
			t.Errorf("%q: Studio = %q, want empty", c.name, ti.Studio)
		}
	}
}

// Mainstream releases flagged adult by words that are not markers there
// (2026-12-20): R1 — an episode title after SxxEyy, R2 — 中文字幕 next
// to a resolution or source tag. See adultOutsideReleaseTags.
func TestAdultReleaseTags(t *testing.T) {
	cases := []struct {
		name  string
		adult bool
	}{
		// R1: episode titles.
		{"Show.Name.S04E17.Episode.with.Free.Porn.mkv", false},
		{"Show Name (1997) - S01E01 - Somebody Gets an Anal Exam (1080p BluRay x265).mkv", false},
		{"Show.Name.S31E04.Episode.Name.XXX.1080p.mkv", false},
		{"Show Name S06E13 Episode Gone 1080p WEBRip.mkv", false},
		{"Show Name - S00E45 - Family Therapy.mkv", false},
		// A season numbered by its year keeps a marker (read as season
		// 50 since long before R1).
		{"Show Name - S1950E43 - Free Porn.mkv", false},
		// An air date after the marker is the episode's.
		{"Show Name - S10E22 - 2005-02-16 - Free Porn SDTV.avi", false},
		// A scene date in front of it makes a scene release, whose
		// marker is part of the scene name.
		{"Studio.24.06.07.Jane.Doe.Harbour.Hotel.Season.2.Episode.10.Low.Tide.XXX.1080p.mp4", true},
		// No title before the marker: the words are the scene name.
		{"S01E13.Name Is a Dirty Slut", true},
		// No season: numbered clips.
		{"Bonus E04 Glory Hole Solo Cam - Busty MILF.mp4", true},
		{"spe352.urban.sexy.and.anal.loving.mp4", true},
		{"E01 Pinhole.XXX Name_1080p.mp4", true},
		{"Studio - Gold 81 - Porn Name.avi", true},
		// Brazzers is parsed as the studio, so no title precedes the
		// marker and R1 does not apply.
		{"Brazzers.S01E01.Stepmom.Name.mp4", true},
		// A frame size is no marker: "1280x720" misread as season 80
		// episode 720 cleared 11 clips of a tube-site rip in the
		// 2026-12-20 export.
		{"Name Name - 1280x720 Stepmom.mp4", true},
		// A season and an episode match apart from each other are loose
		// hits on a date or a hash, not a marker: the studio and the CN
		// word behind them still count.
		{"01.02.2026 Name Name 3 Evil Angel 1080p.mp4", true},
		{"2963 - 5C336D8E-7FE0-4AE6 - 名字 淫妻.mp4", true},
		// R2: the subtitle note of a CN release.
		{"【高清剧集网发布 www.EXAMPLE.com】片名[第01-10集][国语配音+中文字幕].Show.Name.S01.2026.2160p.WEB-DL.H265.DDP5.1-GRP", false},
		{"【高清剧集网发布 www.EXAMPLE.com】片名[中文字幕].Movie.Name.2016.2160p.WEB-DL.AAC2.0.H.265-GRP", false},
		// A frame size is a resolution tag like "1080p".
		{"片名 中文字幕 (1920x1080).mp4", false},
		// No release tags, or another CN marker beside it.
		{"PPPD-350-中文字幕", true},
		{"ROE-298-中文字幕", true},
		{"[中文字幕]Studio.26.01.02.Name.And.Name", true},
		{"无码中文字幕.Movie.2016.1080p", true},
		{"片名.中出.中文字幕.2016.1080p.WEB-DL", true},
		// Every occurrence counts, the one after 中文字幕 too.
		{"片名.中文字幕.无码.2016.1080p.WEB-DL", true},
		// A scene date: a scene release with CN subtitles, "4K" or not.
		{"[中文字幕]Studio.26.01.02.Name.And.Name.4K-C", true},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Adult != c.adult {
			t.Errorf("%q: Adult = %v, want %v", c.name, ti.Adult, c.adult)
		}
	}
}

// adultMatcher keeps the first pattern that matches. In these names that
// is the keyword in the episode title (R1 discounts it), while a later
// pattern — a studio or a CN marker — sits in front of the marker and
// must keep the flag.
func TestAdultReleaseTagsAllPatterns(t *testing.T) {
	for _, name := range []string{
		"Brazzers - Show Name S01E01 Stepmom.mp4",
		"Show.Name.Brazzers.S01E01.Stepmom.mp4",
		"巨乳.Show.Name.S01E01.Stepmom.mp4",
	} {
		ti, err := Parse(&TorrentInfo{}, name)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if !ti.Adult {
			t.Errorf("%q: Adult = false, want true", name)
		}
	}
}

// Parse merges into the caller's struct (Map only sets fields), so the
// rules clear only a flag this parse set, never one the caller brought.
func TestAdultReleaseTagsKeepsCallerFlag(t *testing.T) {
	ti, err := Parse(&TorrentInfo{Adult: true}, "Show.Name.S04E17.Episode.with.Free.Porn.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if !ti.Adult {
		t.Error("Adult = false, want the caller's true kept")
	}
}

// A WxH frame size is a resolution, not a season and episode (2026-12-21):
// "05 (1920x1080)" read as season 20, "(1280x720)" as season 80 episode
// 720 — about 219k episode rows from ~10.6k resources in production.
func TestResolutionFrameSize(t *testing.T) {
	cases := []struct {
		name            string
		title           string
		season, episode int
		year            int
		resolution      string
	}{
		{"The Harbour Clerk - 05 (1920x1080).mkv", "The Harbour Clerk", 0, 5, 0, "1080p"},
		{"Lantern Row 1280x720 - 07.mp4", "Lantern Row", 0, 7, 0, "720p"},
		{"Lantern Row 1280X720 - 07.mp4", "Lantern Row", 0, 7, 0, "720p"},
		{"Wedding Island NZ Season 2 (1280x720)", "Wedding Island NZ", 2, 0, 0, "720p"},
		// A match sits where it was found, not where its text first
		// occurs: the "20" of "1920x1080" used to land on the episode
		// number and read as season 20.
		{"Saltmarrow - 20 [1920x1080].mkv", "Saltmarrow", 0, 20, 0, "1080p"},
		// Glued on the left, or with a scan suffix.
		{"Saltmarrow HD1280x720 - 03.mkv", "Saltmarrow HD", 0, 3, 0, "720p"},
		{"Saltmarrow 1920x1080p - 04.mkv", "Saltmarrow", 0, 4, 0, "1080p"},
		{"Saltmarrow 1440x1080i - 04.ts", "Saltmarrow", 0, 4, 0, "1080p"},
		// The label wins and the size beside it is claimed too.
		{"Saltmarrow 1080p 1920x1080 - 03.mkv", "Saltmarrow", 0, 3, 0, "1080p"},
		{"Saltmarrow 1080p 1920x1080p - 03.mkv", "Saltmarrow", 0, 3, 0, "1080p"},
		{"Saltmarrow BD1080p 1920x1080i - 03.mkv", "Saltmarrow", 0, 3, 0, "1080p"},
		// A VR field of view is claimed, but is no resolution.
		{"Saltmarrow 180x180 3dh LR.mp4", "Saltmarrow", 0, 0, 0, ""},
		// A bare trailing number is no episode marker; before the fix it
		// was season 40, episode 480.
		{"Paper Kites [640x480] 12.avi", "Paper Kites", 0, 0, 0, "480p"},
		{"Copper Gate (1920x1080)", "Copper Gate", 0, 0, 0, "1080p"},
		// The width also stops reading as a year past the multiplication sign.
		{"Copper Gate (1920×1080)", "Copper Gate", 0, 0, 0, "1080p"},
		{"Copper Gate 720x576 - 03.avi", "Copper Gate", 0, 3, 0, "576p"},
		{"Copper Gate 3840x2160 - 02.mkv", "Copper Gate", 0, 2, 0, "2160p"},
		{"The.Harbour.Clerk.S03E05.1920x1080.mkv", "The Harbour Clerk", 3, 5, 0, "1080p"},
		// Narrower than 16:9 still carries its height, and so do the
		// panel sizes 1% past it.
		{"Copper Gate 1440x1080 - 04.mp4", "Copper Gate", 0, 4, 0, "1080p"},
		{"Copper Gate 1368x768 - 04.mp4", "Copper Gate", 0, 4, 0, "768p"},
		// A cropped or portrait frame keeps its size: "800p" would sell a
		// scope 1080p encode short, "1920p" a phone clip long.
		{"Copper.Gate.2019.1920x800.BDRip.mkv", "Copper Gate", 0, 0, 2019, "1920x800"},
		{"Copper Gate (1920×800)", "Copper Gate", 0, 0, 0, "1920x800"},
		{"Copper Gate Clip 1080x1920.mp4", "Copper Gate Clip", 0, 0, 0, "1080x1920"},
		// The frame size goes first and the real marker beside it still
		// wins; before the fix both names read season 80 / 20.
		{"The Harbour Clerk 1280x720 01x05.mkv", "The Harbour Clerk", 1, 5, 0, "720p"},
		{"Quiet.Harbor.Days.1920x1080.2xRus.mkv", "Quiet Harbor Days", 0, 0, 0, "1080p"},
		// Forms next to it that must not become a resolution.
		{"The Harbour Clerk 01x05 HDTV x264", "The Harbour Clerk", 1, 5, 0, ""},
		{"The.Harbour.Clerk.S01E01.720p.x265.mkv", "The Harbour Clerk", 1, 1, 0, "720p"},
		{"Quiet.Harbor.Days.1997.1080p.BluRay.2xRus.Eng.mkv", "Quiet Harbor Days", 0, 0, 1997, "1080p"},
		{"Quiet.Harbor.Days.1997.BDRip.3xUkr.1.4GB.mkv", "Quiet Harbor Days", 0, 0, 1997, ""},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.title || ti.Season != c.season || ti.Episode != c.episode ||
			ti.Year != c.year || ti.Resolution != c.resolution {
			t.Errorf("%q: Title, Season, Episode, Year, Resolution = %q, %d, %d, %d, %q, want %q, %d, %d, %d, %q",
				c.name, ti.Title, ti.Season, ti.Episode, ti.Year, ti.Resolution,
				c.title, c.season, c.episode, c.year, c.resolution)
		}
	}
	// Codec and size keep their own fields beside a frame size.
	ti, err := Parse(&TorrentInfo{}, "Copper.Gate.S02E04.1280x720.x264.1.4GB.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if ti.Resolution != "720p" || ti.Codec != "x264" || ti.Size != "1.4GB" || ti.Season != 2 || ti.Episode != 4 {
		t.Errorf("Resolution, Codec, Size, Season, Episode = %q, %q, %q, %d, %d, want 720p, x264, 1.4GB, 2, 4",
			ti.Resolution, ti.Codec, ti.Size, ti.Season, ti.Episode)
	}
	// No frame is under 200 lines: "2026x29" and a daily show's
	// "2025x150" are year×episode, and their parse stays what it was
	// before the frame-size arm.
	for _, c := range []struct {
		name            string
		season, episode int
	}{
		{"Copper.Gate.2026x29.WEB", 26, 29},
		{"Copper.Gate.2025x150.HDTV.mkv", 25, 150},
	} {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatal(err)
		}
		if ti.Resolution != "" || ti.Season != c.season || ti.Episode != c.episode {
			t.Errorf("%q: Resolution, Season, Episode = %q, %d, %d, want \"\", %d, %d",
				c.name, ti.Resolution, ti.Season, ti.Episode, c.season, c.episode)
		}
	}
}

func TestSeasonMarkers(t *testing.T) {
	cases := []struct {
		name            string
		title           string
		season, episode int
	}{
		// The season word anywhere in a segment, and its words leave the
		// title. A film named that way pays for it (see the Season arms).
		{"Saltmarrow Season 2", "Saltmarrow", 2, 0},
		{"Saltmarrow - Season 2", "Saltmarrow", 2, 0},
		{"Saltmarrow.Season.03.1080p.WEB", "Saltmarrow", 3, 0},
		{"Saltmarrow Season2 - 01 (1440x1080 AAC).ts", "Saltmarrow", 2, 1},
		{"Saltmarrow Season 1 EP01 Low Tide.mp4", "Saltmarrow", 1, 1},
		{"Saltmarrow Сезон 1", "Saltmarrow", 1, 0},
		{"Season 1", "", 1, 0},
		// "Series" is the British season.
		{"Series 1", "", 1, 0},
		{"UK - 2015 - The Harbour Clerk - Series 1 - 10 (1280x720) Episodes", "UK", 1, 10},
		// A list or a range names no one season, and leaves the title.
		{"Saltmarrow Seasons 1-3", "Saltmarrow", 0, 0},
		{"Saltmarrow Season 1 to 6 720p", "Saltmarrow", 0, 0},
		{"Saltmarrow Series 1 & 2", "Saltmarrow", 0, 0},
		{"Saltmarrow Сезон 1-4 SATRip", "Saltmarrow", 0, 0},
		{"Saltmarrow Seasons 20-", "Saltmarrow", 0, 0},
		// A spaced range after the plural, in brackets, or with a dash.
		// The singular with " - " unbracketed is season and episode
		// (the "Series 1 - 10" name above).
		{"Saltmarrow Seasons 1 - 5 1080p", "Saltmarrow", 0, 0},
		{"Saltmarrow Animated TV Series [Season 1 - 4] [DVD+WEBrip] 480p", "Saltmarrow Animated TV Series", 0, 0},
		{"Saltmarrow (Season 1 - 3) Complete", "Saltmarrow", 0, 0},
		{"Saltmarrow Season 1 – 3", "Saltmarrow", 0, 0},
		{"Saltmarrow Season 1—3", "Saltmarrow", 0, 0},
		// The ordinal form, and " - " is no separator of the word form:
		// the 03 is the episode.
		{"Saltmarrow 2nd Season - 03 [1080p].mkv", "Saltmarrow", 2, 3},
		// The ordinal before the word form, which would take "Season 05"
		// out of "<ordinal> Season 05"; the ordinal spelled out.
		{"Saltmarrow 2nd Season 05.mkv", "Saltmarrow", 2, 5},
		{"Saltmarrow Second Season - 04.mkv", "Saltmarrow", 2, 4},
		{"Saltmarrow Third Season", "Saltmarrow", 3, 0},
		// A season word between a title and its year names a film.
		{"Saltmarrow Season 3 (2010) 720p", "Saltmarrow Season 3", 0, 0},
		{"Saltmarrow.Series.2.2008.1080p", "Saltmarrow Series 2", 0, 0},
		{"Saltmarrow.Season.3.XviD.2010.CAM.mp4", "Saltmarrow Season 3", 0, 0},
		// The number in front of the word is the season, and the one
		// after it the episode when it is numbered in front of its own
		// word; numbered after it, the one after the season word stays
		// the season.
		{"Saltmarrow - 1 сезон 4 серия.mp4", "Saltmarrow", 1, 4},
		{"Saltmarrow 1. Sezon 4. Bölüm.mp4", "Saltmarrow", 1, 4},
		{"Saltmarrow.2011.(8.sezon.14.seriya.iz.24).avi", "Saltmarrow", 8, 14},
		{"Saltmarrow.sezon.01.ser.2014.Rus.avi", "Saltmarrow sezon", 0, 1},
		{"Saltmarrow. Сезон 1. Серия 10.mp4", "Saltmarrow", 1, 10},
		{"4 Season", "", 4, 0},
		{"Saltmarrow.1994-2009.WEB-DLRip_1-15.season_[Grp]", "Saltmarrow", 0, 0},
		{"Saltmarrow Book 3 Season 1 720p", "Saltmarrow Book 3", 1, 0},
		{"Saltmarrow (Season 1 series 1-14).2002", "Saltmarrow", 1, 0},
		{"Saltmarrow Book 3 Season 1 (2021)", "Saltmarrow Book 3 Season 1", 0, 0},
		// "épisode", and the "[Cap.202]" of Spanish packs.
		{"Saltmarrow saison 10 épisode 07.mp4", "Saltmarrow", 10, 7},
		{"Saltmarrow - Temporada 2 [HDTV 720p][Cap.202][AC3 5.1].mkv", "Saltmarrow", 2, 2},
		// Without the season word the mark gives the season too: its last
		// two digits are the episode. Without a bracket it is a word.
		{"Saltmarrow [HDTV 720p][Cap.103]", "Saltmarrow", 1, 3},
		{"Saltmarrow [HDTV 1080p][Cap.1708](grp.com).mkv", "Saltmarrow", 17, 8},
		{"Saltmarrow [HDTV][Cap202]", "Saltmarrow", 2, 2},
		{"Saltmarrow [HDTV 720p][Cap.101_108]", "Saltmarrow", 1, 0},
		{"Saltmarrow - Temp.5 [HDTV][Cap.515][Spanish].avi", "Saltmarrow", 5, 15},
		{"Saltmarrow - Room Temp 72.mkv", "Saltmarrow - Room Temp 72", 0, 0},
		{"Saltmarrow [HDTV 720p][Cap.12]", "Saltmarrow", 0, 0},
		{"The.Saltmarrow.Cap.2010.720p.mkv", "The Saltmarrow Cap", 0, 0},
		{"The Saltmarrow Cap 103 720p.mkv", "The Saltmarrow Cap", 0, 103},
		{"Saltmarrow Room Temp.72 1080p.mkv", "Saltmarrow Room Temp 72", 0, 0},
		// The word in other languages.
		{"Saltmarrow kausi 01 Low Tide", "Saltmarrow", 1, 0},
		{"Staffel 14", "", 14, 0},
		{"Saltmarrow - Temporada 2 [HDTV 720p]", "Saltmarrow", 2, 0},
		{"Saltmarrow säsong 1", "Saltmarrow", 1, 0},
		// "T01E02" and "T08EP06": the Spanish and Portuguese season letter.
		{"Saltmarrow T01E02 - Low Tide.mkv", "Saltmarrow", 1, 2},
		{"Saltmarrow.T08EP06.mp4", "Saltmarrow", 8, 6},
		// "NxNN" glued to a word is a season, unless a letter or digit
		// follows, as in a hash (its "x45" episode is older than this).
		{"Saltmarrow1x02.avi", "Saltmarrow", 1, 2},
		{"Low Tide b3x45c.mp4", "Low Tide b3", 0, 45},
		// "Chapter1 EP04": the chapter is the season.
		{"Saltmarrow Chapter1 EP04.mp4", "Saltmarrow", 1, 4},
		// An aspect ratio is no "16x9" season and episode.
		{"Saltmarrow 16x9 PAL.avi", "Saltmarrow", 0, 0},
		{"Saltmarrow 4x3.avi", "Saltmarrow", 0, 0},
		// No digit or "-" after the number: an episode range, a year.
		{"Saltmarrow SERIES 1-110", "Saltmarrow SERIES 1-110", 0, 0},
		{"Saltmarrow Season 2024", "Saltmarrow Season", 0, 0},
		// The word only as a whole word.
		{"Saltmarrow Offseason 2.mkv", "Saltmarrow Offseason 2", 0, 0},
		// An 8-hex CRC is no "2E0" season marker.
		{"[Group] Saltmarrow - 05 [1080p][2E0F5096].mkv", "Saltmarrow", 0, 5},
		{"[Group] Saltmarrow - 05 (1080p) (1E34D08D).mkv", "Saltmarrow", 0, 5},
		// Nor "5 1 E" of an audio track, nor a marker inside a word or a
		// hash.
		{"Saltmarrow DDP Atmos 5 1 English - GRP.mkv", "Saltmarrow", 0, 0},
		{"Saltm4r1e5 Low Tide.mp4", "Saltm4r1e5 Low Tide", 0, 0},
		{"Low Tide 65EKA4.mp4", "Low Tide 65EKA4", 0, 0},
		// Nor the 265 of a second codec tag.
		{"[Grp] Saltmarrow - 1086 [1080p][HEVC 10bit x265][AAC].mkv", "Saltmarrow", 0, 1086},
		{"Saltmarrow 1x265 Low Tide.mkv", "Saltmarrow", 1, 265},
		// The marker forms beside them.
		{"Saltmarrow S04X01 Low Tide.mp4", "Saltmarrow", 4, 1},
		{"Saltmarrow S02EP01.mkv", "Saltmarrow", 2, 1},
		{"Saltmarrow_3x05_Low_Tide.avi", "Saltmarrow", 3, 5},
		// A film collection sorted by year: the leading year is no
		// "NN - <Title>" episode once Year has taken the trailing one.
		{"1995 - The Harbour Clerk (1995).mkv", "The Harbour Clerk", 0, 0},
		{"2009 - The Harbour Clerk[2009]DvDrip[Eng].avi", "The Harbour Clerk", 0, 0},
		{"2000 - Saltmarrow 2000.AVI", "Saltmarrow 2000", 0, 0},
		// A year given twice is claimed where it first stands.
		{"Saltmarrow.2014.2014.720p.mkv", "Saltmarrow", 0, 0},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.title || ti.Season != c.season || ti.Episode != c.episode {
			t.Errorf("%q: Title, Season, Episode = %q, %d, %d, want %q, %d, %d",
				c.name, ti.Title, ti.Season, ti.Episode, c.title, c.season, c.episode)
		}
	}
}

// TestFansubEpisodeNumbers covers the episode numbers of fansub names
// that carry no "- NN" and no "Episode": a CRC used to give them a
// season, and with it the pack stayed a series.
func TestFansubEpisodeNumbers(t *testing.T) {
	cases := []struct {
		name    string
		title   string
		episode int
	}{
		// "[Grp] <Show> NN" before a bracket of release tags or a CRC.
		{"[Grp] Saltmarrow 05 (BD 1280x720 x264 AAC) [801B0885].mp4", "Saltmarrow", 5},
		{"[Grp] Saltmarrow 01v2 (BD 1280x720 x264 AAC).mkv", "Saltmarrow", 1},
		{"[Grp].Saltmarrow.01.[1280x720].[979152CB].mkv", "Saltmarrow", 1},
		{"[Grp] Saltmarrow - Mini 04 [89A3C55B] (720p).mp4", "Saltmarrow - Mini", 4},
		// The number before a release word.
		{"[Grp] Saltmarrow 10 SD.avi", "Saltmarrow", 10},
		{"[Grp]Saltmarrow - Low Tide 08 WEBDL 1080p h264 [19E48EF4].mp4", "Saltmarrow - Low Tide", 8},
		// "#NN" after a leading [Grp] only: a clip pack numbers its
		// files "#10 <Name>, <Name>.mp4".
		{"[Grp] Saltmarrow #07 (BD 1440x1080 FLAC).mkv", "Saltmarrow", 7},
		{"#10 Low Tide, High Tide.mp4", "#10 Low Tide, High Tide", 0},
		// "第NN話".
		{"[Grp] Saltmarrow 第03話 (BD 1920x1080).mkv", "Saltmarrow", 3},
		// "[Grp][<Show>][NN][...]".
		{"[Grp][Saltmarrow][04][DVDRip][640x480][4DBF77A1].mp4", "", 4},
		// "<Show>_[NN]_[Grp]_[...]", the name in front of the number.
		{"Saltmarrow_[01]_[Grp]_[WEBRip_1080p].mkv", "Saltmarrow", 1},
		{"Saltmarrow_Low_Tide_[278]_[ru_jp]_[Grp].mkv", "Saltmarrow Low Tide", 278},
		{"[Grp][1080p][Saltmarrow] [05].mkv", "", 5},
		{"[Grp] Saltmarrow [720] [05].mkv", "Saltmarrow", 5},
		{"Saltmarrow_[240]_[Grp]_[WEBRip_720p].mkv", "Saltmarrow", 240},
		// Not a release group's number, a film's place in a collection or a
		// frame height; a later arm reads the episode.
		{"The Salt Road 2014 1080p BluRay AV1 Opus 5.1 [981].mkv", "The Salt Road", 0},
		{"The Salt Road (1937) [01].mkv", "The Salt Road", 0},
		{"The Salt Road [01] (1937) BDRip.avi", "The Salt Road", 0},
		{"The Salt Road [01] [1937].avi", "The Salt Road", 0},
		{"The Salt Road (1937) - [01].avi", "The Salt Road", 0},
		{"Saltmarrow [01]футбол.avi", "Saltmarrow", 1},
		{"Saltmarrow (2024) 3 [01].mkv", "Saltmarrow", 1},
		{"[Grp] Saltmarrow - 1086 [720].mkv", "Saltmarrow", 1086},
		// Four digits after " - " before a bracket; a trailing group is
		// no episode.
		{"[Grp] Saltmarrow - 1086 [1080p][6AC1FAC7].mp4", "Saltmarrow", 1086},
		{"Saltmarrow (2014) 1080p BrRip - 1046", "Saltmarrow", 0},
		// A year there stays a year.
		{"[Grp] Saltmarrow - 2019 [1080p].mkv", "Saltmarrow", 0},
	}
	for _, c := range cases {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.title || ti.Season != 0 || ti.Episode != c.episode {
			t.Errorf("%q: Title, Season, Episode = %q, %d, %d, want %q, 0, %d",
				c.name, ti.Title, ti.Season, ti.Episode, c.title, c.episode)
		}
	}
}

// A year to come belongs to the title, a site or a clock, not to the year.
func TestYearBound(t *testing.T) {
	setYear(t, 2028)
	for _, c := range []struct {
		name, title string
		year        int
	}{
		{"Saltmarrow Tide 2049.HDRip.XviD.avi", "Saltmarrow Tide 2049", 0},
		{"Saltmarrow.Tide.2049.2017.1080p.BluRay.mkv", "Saltmarrow Tide 2049", 2017},
		{"Saltmarrow.Tide.2029.1080p.BluRay.mkv", "Saltmarrow Tide", 2029},
		{"2048.cc-11.mp4", "2048 cc-11", 0},
		{"Saltmarrow Tide 2049 - 2017 BDRip.mkv", "Saltmarrow Tide 2049", 2017},
		// Nor is it an episode.
		{"Saltmarrow Tide 2049 - Extended.mkv", "Saltmarrow Tide 2049", 0},
		{"Saltmarrow Tide - 2049 [1080p].mkv", "Saltmarrow Tide - 2049", 0},
		{"Saltmarrow Tide 2012 - Extended 2014.mkv", "Saltmarrow Tide 2012", 2014},
	} {
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.title || ti.Year != c.year || ti.Episode != 0 {
			t.Errorf("%q: %q, %d, episode %d; want %q, %d", c.name, ti.Title, ti.Year, ti.Episode, c.title, c.year)
		}
	}
}

func setYear(t *testing.T, y int) {
	now = func() time.Time { return time.Date(y, time.June, 1, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
}

// The bound goes with the calendar: a year is one from the year before it.
func TestYearBoundMoves(t *testing.T) {
	for _, c := range []struct {
		clock       int
		name, title string
		year        int
	}{
		{2026, "Saltmarrow.Tide.2027.1080p.BluRay.mkv", "Saltmarrow Tide", 2027},
		{2026, "Saltmarrow.Tide.2028.1080p.BluRay.mkv", "Saltmarrow Tide 2028", 0},
		{2028, "Saltmarrow.Tide.2030.1080p.BluRay.mkv", "Saltmarrow Tide 2030", 0},
		{2029, "Saltmarrow.Tide.2030.1080p.BluRay.mkv", "Saltmarrow Tide", 2030},
		{2035, "Saltmarrow.Tide.2034.1080p.BluRay.mkv", "Saltmarrow Tide", 2034},
		{2035, "Saltmarrow Tide 2049 - Extended.mkv", "Saltmarrow Tide 2049", 0},
		{2035, "Saltmarrow Tide S01-S03 2031-2034.mkv", "Saltmarrow Tide", 2031},
		{2050, "Saltmarrow Tide 2049 - Extended.mkv", "Saltmarrow Tide", 2049},
	} {
		setYear(t, c.clock)
		ti, err := Parse(&TorrentInfo{}, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if ti.Title != c.title || ti.Year != c.year || ti.Episode != 0 {
			t.Errorf("in %d %q: %q, %d, episode %d; want %q, %d", c.clock, c.name, ti.Title, ti.Year, ti.Episode, c.title, c.year)
		}
	}
}
