package enrich

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/webtor-io/web-ui/models"
	tm "github.com/webtor-io/web-ui/models/tmdb"
)

func person(name string, kv ...string) map[string]any {
	p := map[string]any{"name": name}
	for i := 0; i+1 < len(kv); i += 2 {
		p[kv[i]] = kv[i+1]
	}
	return p
}

func TestCreditsFromMetadata(t *testing.T) {
	movie := map[string]any{
		"credits": map[string]any{
			"crew": []any{
				person("Writer A", "job", "Screenplay"),
				person("Director A", "job", "Director"),
				person("Director A", "job", "Director"),
				person("Director B", "job", "Director"),
				person("Director C", "job", "Director"),
			},
			"cast": []any{
				person("Actor A", "profile_path", "/aaaaaaaa.jpg"), person(" "), person("Actor B"), "junk",
				person("Actor C"), person("Actor D"), person("Actor E"), person("Actor F"),
				person("Actor G"), person("Actor H"), person("Actor I"),
			},
		},
	}
	series := map[string]any{
		"created_by": []any{person("Creator A")},
		"credits":    map[string]any{"cast": []any{person("Actor A")}},
	}
	adult := map[string]any{"adult": true, "credits": movie["credits"]}

	cases := []struct {
		name string
		md   map[string]any
		want *Credits
	}{
		{"movie: directors deduped and capped, cast capped in billing order, photo file name without the slash", movie, &Credits{
			Directors: []string{"Director A", "Director B"},
			Cast: []CastMember{{Name: "Actor A", Profile: "aaaaaaaa.jpg"}, {Name: "Actor B"}, {Name: "Actor C"}, {Name: "Actor D"},
				{Name: "Actor E"}, {Name: "Actor F"}, {Name: "Actor G"}, {Name: "Actor H"}},
		}},
		{"series without crew: creators only", series, &Credits{
			Creators: []string{"Creator A"},
			Cast:     []CastMember{{Name: "Actor A"}},
		}},
		{"adult title answers empty", adult, &Credits{}},
		{"row without credits answers empty", map[string]any{"title": "x"}, &Credits{}},
	}
	for _, c := range cases {
		if got := creditsFromMetadata(c.md, nil, ""); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestOtherTitle(t *testing.T) {
	film := &tm.Info{Type: tm.TmdbTypeMovie}
	cases := []struct {
		name    string
		videoID string
		ct      models.ContentType
		want    bool
	}{
		{"tmdbN film row for a film", "tmdb7", models.ContentTypeMovie, false},
		{"tmdbN film row for a series is another title", "tmdb7", models.ContentTypeSeries, true},
		{"an IMDB id names one title, type hint ignored", "tt7", models.ContentTypeSeries, false},
	}
	for _, c := range cases {
		if got := otherTitle(film, c.videoID, c.ct); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// withID is person() with a TMDB person id, as JSON decodes it.
func withID(id float64, p map[string]any) map[string]any {
	p["id"] = id
	return p
}

func TestCreditsLocalizedNames(t *testing.T) {
	md := map[string]any{
		"created_by": []any{withID(30, person("Creator A"))},
		"credits": map[string]any{
			"crew": []any{
				withID(10, person("Director A", "job", "Director")),
				withID(11, person("Writer A", "job", "Screenplay")),
			},
			"cast": []any{
				withID(20, person("Actor A", "profile_path", "/aaaaaaaa.jpg")),
				withID(20, person("Actor A")), // a second role
				withID(21, person("Actor B")),
				withID(22, person("Actor B")), // another person of the same name
				person("Actor C"),
				person("Actor C"),
			},
		},
	}
	english := &Credits{
		Directors: []string{"Director A"},
		Creators:  []string{"Creator A"},
		// Id-less entries are told apart by name.
		Cast: []CastMember{{Name: "Actor A", Profile: "aaaaaaaa.jpg"}, {Name: "Actor B"}, {Name: "Actor B"}, {Name: "Actor C"}},
	}
	if got := creditsFromMetadata(md, nil, "ru"); !reflect.DeepEqual(got, english) {
		t.Errorf("no names: got %+v, want %+v", got, english)
	}
	// All or nothing, by the page's script (inPageScript: on ru and zh a name
	// with a letter of Cyrillic, of Han or kana; on the rest every letter
	// Latin): the names of the language when every one shown is such a name,
	// a person the row lacks keeping the English name; otherwise every name
	// the original -- half Cyrillic, half Latin read as a broken page (2026-12
	// audit). Actor C has no id: its name stands for none.
	md["credits"].(map[string]any)["cast"] = md["credits"].(map[string]any)["cast"].([]any)[:4]
	english.Cast = english.Cast[:3]
	ru := map[string]string{"10": "Режиссёр А", "30": "Создатель А", "20": "Актёр А", "21": "Актёр Б", "22": "Актёр Б", "11": "Сценарист А"}
	ruWant := &Credits{
		Directors: []string{"Режиссёр А"},
		Creators:  []string{"Создатель А"},
		Cast:      []CastMember{{Name: "Актёр А", Profile: "aaaaaaaa.jpg"}, {Name: "Актёр Б"}, {Name: "Актёр Б"}},
	}
	without := func(m map[string]string, id, as string) map[string]string {
		m = maps.Clone(m)
		if delete(m, id); as != "" {
			m[id] = as
		}
		return m
	}
	// A person whose TMDB name is already Cyrillic: the row has nothing
	// else for them, and the page stays in one script.
	cyrillic := func() map[string]any {
		c := maps.Clone(md)
		cr := maps.Clone(md["credits"].(map[string]any))
		cast := append([]any{}, cr["cast"].([]any)...)
		cast[3] = withID(22, person("Актёр Г"))
		cr["cast"], c["credits"] = cast, cr
		return c
	}()
	zh := map[string]string{"10": "导演甲", "30": "创作者甲", "20": "演员甲", "21": "演员乙", "22": "演员丙"}
	for _, c := range []struct {
		name  string
		md    map[string]any
		names map[string]string
		lang  string
		want  *Credits
	}{
		{"ru, every name Cyrillic", md, ru, "ru", ruWant},
		{"ru, one in the row as its TMDB name, already Cyrillic", cyrillic, without(ru, "22", ""), "ru",
			&Credits{Directors: ruWant.Directors, Creators: ruWant.Creators, Cast: []CastMember{{Name: "Актёр А", Profile: "aaaaaaaa.jpg"}, {Name: "Актёр Б"}, {Name: "Актёр Г"}}}},
		{"ru, one missing: its English name is Latin", md, without(ru, "21", ""), "ru", english},
		{"ru, one stored under its English name", md, without(ru, "21", "Actor B"), "ru", english},
		{"ru, a director left in Latin", md, without(ru, "10", ""), "ru", english},
		{"de, a Latin language: laid over one by one, as before", md, map[string]string{"20": "Schauspieler A"}, "de",
			&Credits{Directors: english.Directors, Creators: english.Creators, Cast: []CastMember{{Name: "Schauspieler A", Profile: "aaaaaaaa.jpg"}, {Name: "Actor B"}, {Name: "Actor B"}}}},
		{"en, the same", md, map[string]string{"30": "Creator Ä"}, "en",
			&Credits{Directors: english.Directors, Creators: []string{"Creator Ä"}, Cast: english.Cast}},
		{"de, a name in another script", md, map[string]string{"20": "Актёр А"}, "de", english},
		{"zh, every name Han", md, zh, "zh",
			&Credits{Directors: []string{"导演甲"}, Creators: []string{"创作者甲"}, Cast: []CastMember{{Name: "演员甲", Profile: "aaaaaaaa.jpg"}, {Name: "演员乙"}, {Name: "演员丙"}}}},
		{"zh, one left in Latin", md, without(zh, "21", ""), "zh", english},
		// A name of the page's script is one with a letter of it: Latin
		// initials in a zh name, kana in a Japanese one, a Latin numeral in
		// a ru one; a name without any (a Latin stage name) is not.
		{"zh, Latin initials in a Han name", md, without(zh, "21", "J·J·艾布拉姆斯"), "zh",
			&Credits{Directors: []string{"导演甲"}, Creators: []string{"创作者甲"}, Cast: []CastMember{{Name: "演员甲", Profile: "aaaaaaaa.jpg"}, {Name: "J·J·艾布拉姆斯"}, {Name: "演员丙"}}}},
		{"zh, a Japanese name in kana and Han", md, without(zh, "22", "やまだ太郎"), "zh",
			&Credits{Directors: []string{"导演甲"}, Creators: []string{"创作者甲"}, Cast: []CastMember{{Name: "演员甲", Profile: "aaaaaaaa.jpg"}, {Name: "演员乙"}, {Name: "やまだ太郎"}}}},
		{"zh, a Japanese name in kana alone", md, without(zh, "22", "やまだ はなこ"), "zh",
			&Credits{Directors: []string{"导演甲"}, Creators: []string{"创作者甲"}, Cast: []CastMember{{Name: "演员甲", Profile: "aaaaaaaa.jpg"}, {Name: "演员乙"}, {Name: "やまだ はなこ"}}}},
		{"ru, a Latin numeral in a Cyrillic name", md, without(ru, "21", "Джон Смит II"), "ru",
			&Credits{Directors: ruWant.Directors, Creators: ruWant.Creators, Cast: []CastMember{{Name: "Актёр А", Profile: "aaaaaaaa.jpg"}, {Name: "Джон Смит II"}, {Name: "Актёр Б"}}}},
		{"ru, a Latin stage name", md, without(ru, "21", "Ice-T"), "ru", english},
	} {
		if got := creditsFromMetadata(c.md, c.names, c.lang); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func readDetails(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

// The fixtures are TMDB's localized details responses (2026-10-31) cut down
// to the person fields.
func TestLocalizedNames(t *testing.T) {
	cases := []struct {
		name    string
		file    string
		size    int
		has     map[string]string
		missing []string
	}{
		{"movie, ru", "localized_movie_ru.json", 21, map[string]string{
			"525":  "Кристофер Нолан", // the director
			"6193": "Леонардо ДиКаприо",
			"3899": "Кэн Ватанабэ",
			// No translation: TMDB's English name, kept like any other.
			"173212":  "Tohoru Masamune",
			"1677267": "Ryan Hayward", // cast entry 19 from 0, the last one read
		}, []string{
			"1334309", // cast entry 20
			"556",     // crew, not a director
		}},
		{"series, ru", "localized_series_ru.json", 9, map[string]string{
			"66633": "Винс Гиллиган", // created_by
			"17419": "Брайан Крэнстон",
		}, []string{"24951"}},
		{"movie, cs", "localized_movie_cs.json", 21, map[string]string{
			"525":  "Christopher Nolan",
			"3899": "Ken Watanabe", // English, where the original name is in Japanese script
		}, nil},
	}
	for _, c := range cases {
		got := localizedNames(readDetails(t, c.file))
		if len(got) != c.size {
			t.Errorf("%s: %d names, want %d: %v", c.name, len(got), c.size, got)
		}
		for id, want := range c.has {
			if got[id] != want {
				t.Errorf("%s: %s = %q, want %q", c.name, id, got[id], want)
			}
		}
		for _, id := range c.missing {
			if n, ok := got[id]; ok {
				t.Errorf("%s: %s = %q, want none", c.name, id, n)
			}
		}
	}

	raw := map[string]any{
		"created_by": []any{withID(1, person(" Создатель А "))},
		"credits": map[string]any{"cast": []any{
			withID(2, person("   ")), withID(3, person("—")), withID(4, person("1990")), withID(5, person("")),
			person("Без id"), "junk",
		}},
	}
	if got, want := localizedNames(raw), map[string]string{"1": "Создатель А"}; !reflect.DeepEqual(got, want) {
		t.Errorf("guards: got %v, want %v", got, want)
	}
	// The cast is read by position, as it is shown: a series' order has gaps.
	var cast []any
	for i, order := range []float64{0, 2, 3, 4, 5, 7, 22, 30} {
		p := withID(float64(100+i), person("Актёр "+strconv.Itoa(i)))
		p["order"] = order
		cast = append(cast, p)
	}
	got := localizedNames(map[string]any{"credits": map[string]any{"cast": cast}})
	if len(got) != 8 || got["106"] != "Актёр 6" || got["107"] != "Актёр 7" {
		t.Errorf("series cast with gaps in its order: got %v, want all 8 (orders 22 and 30 too)", got)
	}
	if got := localizedNames(map[string]any{}); got == nil || len(got) != 0 {
		t.Errorf("a response without credits: got %#v, want an empty map (stored as '{}', not NULL)", got)
	}
}
