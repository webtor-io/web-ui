package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const linkTestID = "a71016d624820123456789abcdef0123456789ab"

var fpHex, fphHex = strings.Repeat("ab", 32), strings.Repeat("cd", 32)

// rest-api's link (url-import Э2) reaches web-ui's readers through the
// shadow field, on a store and on a read; a torrent has none, and the
// wrappers the rest of web-ui calls still answer.
func TestResourceCarriesTheLink(t *testing.T) {
	body := `{"id":"` + linkTestID + `","name":"b.mp4","size":734003200,"files_count":1,"private":false,` +
		`"link":{"kind":"direct","host":"files.example.org","fp":"` + fpHex + `","fph":"` + fphHex + `","secure":true,"strong":true,"desc":"Words of the post."}}`
	want := &ResourceLink{Kind: "direct", Host: "files.example.org", Fp: fpHex, Fph: fphHex, Secure: true, Strong: true, Desc: "Words of the post."}
	s := restAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/resource", r.URL.Path == "/resource/"+linkTestID:
			_, _ = w.Write([]byte(body))
		case r.URL.Path == "/resource/"+cacheTestHash:
			_, _ = w.Write([]byte(`{"id":"` + cacheTestHash + `","name":"t","private":true}`))
		default:
			t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
		}
	})
	ctx := context.Background()
	st, err := s.StoreResourceWithLink(ctx, &Claims{}, []byte("https://files.example.org/a/b.mp4"), "")
	if err != nil || st == nil || !reflect.DeepEqual(st.Link, want) {
		t.Fatalf("store: %+v, %v", st, err)
	}
	got, err := s.GetResourceWithLink(ctx, &Claims{}, linkTestID)
	if err != nil || got == nil || !reflect.DeepEqual(got.Link, want) {
		t.Fatalf("read: %+v, %v", got, err)
	}
	if tr, err := s.GetResourceWithLink(ctx, &Claims{}, cacheTestHash); err != nil || tr == nil || tr.Link != nil {
		t.Errorf("a torrent: %+v, %v", tr, err)
	}
	if r, err := s.GetResource(ctx, &Claims{}, linkTestID); err != nil || r == nil || r.ID != linkTestID {
		t.Errorf("GetResource: %+v, %v", r, err)
	}
	// The wrapper hands its readers (Vault, posters) the module's own flag.
	if r, err := s.GetResource(ctx, &Claims{}, cacheTestHash); err != nil || r == nil || !r.Private {
		t.Errorf("GetResource of a private torrent: %+v, %v; want Private", r, err)
	}
	if r, err := s.StoreResourcePick(ctx, &Claims{}, []byte("https://files.example.org/a/b.mp4"), ""); err != nil || r == nil || r.ID != linkTestID {
		t.Errorf("StoreResourcePick: %+v, %v", r, err)
	}
}
