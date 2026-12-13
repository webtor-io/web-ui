package api

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/pkg/errors"
)

// rest-api decides who may add a torrent to a library: the resource is asked
// for with the user's claims. The .torrent the row is made of is then read as
// web-ui itself, since rest-api serves a private torrent's .torrent to no user.
func TestLibraryTorrent(t *testing.T) {
	const uid = "76543210fedcba9876543210fedcba9876543210"
	info := metainfo.Info{Name: "probe", PieceLength: 16384, Length: 1, Pieces: make([]byte, 20), Private: &[]bool{true}[0]}
	var torrent bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}).Write(&torrent); err != nil {
		t.Fatal(err)
	}
	const linkID = "a71016d624820123456789abcdef0123456789ab"
	for _, c := range []struct {
		name     string
		id       string
		status   int
		body     string
		code     string
		wantInfo bool
		torrent  bool // the .torrent is asked for
	}{
		{"private with a record", cacheTestHash, http.StatusOK, `{"id":"` + cacheTestHash + `","private":true}`, "", true, true},
		{"no record", cacheTestHash, http.StatusForbidden, `{"error":"x","code":"private_torrent","reason":"no_record"}`, CodePrivateTorrent, false, false},
		{"not stored", cacheTestHash, http.StatusNotFound, `{"error":"not found"}`, "", false, false},
		{"a link", linkID, http.StatusOK, `{"id":"` + linkID + `","name":"b.mp4","size":734003200,"link":{"kind":"clip","host":"v.example"}}`, "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := false
			s := restAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
				cl := claimsOf(t, r)
				switch r.URL.Path {
				case "/resource/" + c.id:
					if cl["uid"] != uid || cl["internal"] != nil {
						t.Errorf("resource token: uid %v internal %v, want the user's", cl["uid"], cl["internal"])
					}
					w.WriteHeader(c.status)
					_, _ = w.Write([]byte(c.body))
				case "/resource/" + c.id + ".torrent":
					asked = true
					if cl["internal"] != true || cl["uid"] != nil {
						t.Errorf(".torrent token: uid %v internal %v, want web-ui's own", cl["uid"], cl["internal"])
					}
					_, _ = w.Write(torrent.Bytes())
				default:
					t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
				}
			})
			got, err := s.LibraryTorrent(context.Background(), &Claims{Uid: uid}, c.id)
			var pe *PrivateError
			if c.code != "" {
				if !errors.As(err, &pe) || pe.Code != c.code || pe.Reason != ReasonNoRecord {
					t.Errorf("err = %#v, want *PrivateError %s", err, c.code)
				}
			} else if err != nil {
				t.Errorf("err = %v", err)
			}
			switch {
			case c.wantInfo:
				if got == nil || got.Info == nil || got.Info.Name != "probe" || got.TorrentSize != int64(torrent.Len()) {
					t.Errorf("item %+v, want probe of %d bytes", got, torrent.Len())
				}
			case c.id == linkID:
				if got == nil || got.Info != nil || got.Name != "b.mp4" || got.Size != 734003200 || got.LinkKind != "clip" || got.LinkHost != "v.example" {
					t.Errorf("item %+v, want b.mp4 of 734003200 bytes, a clip of v.example, without metainfo", got)
				}
			default:
				if got != nil {
					t.Errorf("item %+v, want nothing", got)
				}
			}
			if asked != c.torrent {
				t.Errorf(".torrent asked for: %v, want %v", asked, c.torrent)
			}
		})
	}
}
