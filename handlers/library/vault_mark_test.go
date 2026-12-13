package library

import (
	"context"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// markRe finds a Vault mark: its state, tone, title and the words a screen
// reader gets.
var markRe = regexp.MustCompile(`<span class="w-vault-mark shrink-0 ([^"]+)" data-vault-state="([^"]+)" title="([^"]+)"><svg [^>]*class="size-4 block" aria-hidden="true">(.*?)</svg><span class="sr-only">([^<]+)</span></span>`)

// markIcons tells the mark's two glyphs apart: the Vault layers, and the
// Vault page's clock for Expiring.
var markIcons = map[string]string{"layers": `<path d="M12 2L2 7l10 5 10-5-10-5z"/>`, "clock": `<path d="M12 6v6h4.5m4.5 0a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z"/>`}

// marks lists each mark in the page as "state tone title|sr-only", and its
// glyph after a slash.
func marks(out string) (got []string) {
	for _, m := range markRe.FindAllStringSubmatch(out, -1) {
		icon := "?"
		for k, p := range markIcons {
			if strings.HasPrefix(m[4], p) {
				icon = k
			}
		}
		got = append(got, m[2]+" "+m[1]+" "+m[3]+"|"+m[5]+"/"+icon)
	}
	return
}

// A row or a card whose resource the user pledged carries the Vault mark in
// the Vault page's words and tone: Saved purple, Loading cyan, Expiring
// pink; one never pledged, none. A row's mark sits before its chevron (a
// gone upload's, where the chevron would be); a card's in the poster's
// bottom right corner, on a dark round. Without Vault (IndexData.Vault
// nil) no mark at all.
func TestLibraryVaultMark(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	const gone = "9c5db5752b7c0123456789abcdef0123456789ac"
	rows := []any{
		&models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Film"}},
		&models.Library{ResourceID: testUpload, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Photos"}},
		&models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.pdf", LinkKind: "direct", LinkHost: "files.example"}},
		&models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip, LinkHost: "video.example"}},
		&models.Library{ResourceID: gone, CreatedAt: added, Gone: true, Torrent: &models.TorrentResource{Name: "Old"}},
	}
	states := map[string]vault.PledgeState{testTorrent: vault.PledgeSaved, testUpload: vault.PledgeLoading, testLink: vault.PledgeExpiring, gone: vault.PledgeSaved}
	counts := models.LibraryCounts{All: 5, Torrents: 1, Uploads: 2, Links: 2, Clips: 1}
	for lang, want := range map[string][]string{
		"en": {"saved text-w-purpleL Vault: Saved|Vault: Saved/layers", "loading text-w-cyan Vault: Loading|Vault: Loading/layers", "expiring text-w-pinkL Vault: Expiring|Vault: Expiring/clock", "saved text-w-purpleL Vault: Saved|Vault: Saved/layers"},
		"ru": {"saved text-w-purpleL Vault: Сохранён|Vault: Сохранён/layers", "loading text-w-cyan Vault: Загружается|Vault: Загружается/layers", "expiring text-w-pinkL Vault: Истекает|Vault: Истекает/clock", "saved text-w-purpleL Vault: Сохранён|Vault: Сохранён/layers"},
	} {
		data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}, Items: rows, Counts: counts, Vault: states}
		out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: lang, Path: "/lib/", Data: data})
		if got := marks(out); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: marks\n%q\nwant\n%q", lang, got, want)
		}
		// Each before its row's chevron, or at a gone row's end.
		for _, id := range []string{testTorrent, testUpload, testLink} {
			if !regexp.MustCompile(`(?s)href="(?:/ru)?/` + id + `".*?data-vault-state="[a-z]+".*?</span></span>\s*<svg [^>]*class="w-4 h-4 text-w-muted/40`).MatchString(out) {
				t.Errorf("%s: %s's mark not before its chevron", lang, id)
			}
		}
		if !regexp.MustCompile(`(?s)>Old</div>.*?data-vault-state="saved".*?</span></span>\s*</div>`).MatchString(out) {
			t.Errorf("%s: the gone upload's mark not at its row's end", lang)
		}
	}

	// Cards: the mark on a dark round in the poster's corner.
	movies := []any{
		&models.Movie{VideoContent: &models.VideoContent{ResourceID: testTorrent, Title: "One"}},
		&models.Movie{VideoContent: &models.VideoContent{ResourceID: testUpload, Title: "Two"}},
		&models.Movie{VideoContent: &models.VideoContent{ResourceID: testClip, Title: "Three"}},
	}
	data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeMovies}, Items: movies, Counts: models.LibraryCounts{All: 2, Movies: 2}, Vault: states}
	out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/movies", Data: data})
	if got, want := marks(out), []string{"saved text-w-purpleL Vault: Saved|Vault: Saved/layers", "loading text-w-cyan Vault: Loading|Vault: Loading/layers"}; !reflect.DeepEqual(got, want) {
		t.Errorf("cards: marks %q, want %q", got, want)
	}
	if n := strings.Count(out, `<span class="absolute bottom-2 right-2 z-10 grid place-items-center size-7 rounded-full bg-black/70"><span class="w-vault-mark`); n != 2 {
		t.Errorf("cards: %d marks on a round in the corner, want 2", n)
	}

	// No Vault, no mark.
	for _, section := range []shared.SectionType{shared.SectionTypeAll, shared.SectionTypeMovies} {
		items := rows
		if section == shared.SectionTypeMovies {
			items = movies
		}
		data := &IndexData{Args: &shared.IndexArgs{Section: section}, Items: items, Counts: models.LibraryCounts{All: 5, Movies: 2}}
		if out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/", Data: data}); strings.Contains(out, "w-vault-mark") {
			t.Errorf("%s: a mark without Vault", section)
		}
	}
}

// The page reads the user's pledges, their states by resource, only where
// Vault is configured: another account's pledge is not the user's.
func TestLibraryVaultStates(t *testing.T) {
	db := pgtest.Start(t)
	h := &Handler{pg: pgtest.CS(t, db)}
	ctx := context.Background()
	user := func() uuid.UUID {
		var id uuid.UUID
		if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	u, other := user(), user()
	const (
		saved    = "1000000000000000000000000000000000000001"
		loading  = "1000000000000000000000000000000000000002"
		expiring = "1000000000000000000000000000000000000003"
		expired  = "1000000000000000000000000000000000000004"
		theirs   = "1000000000000000000000000000000000000005"
	)
	for _, r := range []struct {
		id                              string
		funded, vaulted, expired, pFund bool
		user                            uuid.UUID
	}{
		{saved, true, true, false, true, u},
		{loading, true, false, false, true, u},
		{expiring, true, true, false, false, u},
		{expired, true, false, true, true, u},
		{theirs, true, true, false, true, other},
	} {
		if _, err := db.Exec(`INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, vaulted, expired, name) VALUES (?, 1, 1, ?, ?, ?, 'n')`, r.id, r.funded, r.vaulted, r.expired); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 1, ?)`, r.id, r.user, r.pFund); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.vaultStates(ctx, false, u); got != nil {
		t.Errorf("without Vault: %v, want nil", got)
	}
	want := map[string]vault.PledgeState{saved: vault.PledgeSaved, loading: vault.PledgeLoading, expiring: vault.PledgeExpiring, expired: vault.PledgeSaved}
	if got := h.vaultStates(ctx, true, u); !reflect.DeepEqual(got, want) {
		t.Errorf("states %v, want %v", got, want)
	}
}
