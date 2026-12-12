package resource

import (
	"regexp"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
)

// The 2026-12 demo audit, the rest: what the resource page draws for it.

// A video's card carries the slow-start box (app/action.js shows it at the
// player's verdict): "taking long", the file's download with its size, Watch
// again and the report form -- buttons that submit the card's own forms, so
// each one's form must be there by its id. Not for an image: no player.
func TestSlowStartBox(t *testing.T) {
	tpl := resourceTemplates(t)
	for _, c := range []struct {
		format ra.MediaFormat
		want   bool
	}{{ra.Video, true}, {ra.Audio, true}, {ra.Image, false}} {
		gd := intentPage("", false)
		gd.Item.MediaFormat = c.format
		out := execute(t, tpl, "file", pageContext("ru", gd))
		box := between(out, `data-slow-start`, `</div>
    </div>`)
		if (box != "") != c.want {
			t.Errorf("%q: box %v, want %v", c.format, box != "", c.want)
			continue
		}
		if !c.want {
			continue
		}
		for _, form := range []string{"form-download-item-mp4", "form-stream-item-mp4"} {
			if !strings.Contains(box, `form="`+form+`"`) {
				t.Errorf("%q: no button for %s", c.format, form)
			}
			if !strings.Contains(out, `id="`+form+`"`) {
				t.Errorf("%q: the box submits %s, and no form has that id", c.format, form)
			}
		}
		for _, want := range []string{
			`data-failed-text="Не удалось запустить видео в браузере"`,
			`data-slow-title="slow">Видео долго запускается</p>`,
			// helpers.Bytes: a no-break space between the number and the unit.
			">Скачать [123\u00a0MB]</button>",
			`>Попробовать ещё раз</button>`,
			`href="/ru/support?cause=2&infohash=` + intentHash + `&filename=Sintel"`,
			`>Сообщить о проблеме</a>`,
		} {
			if !strings.Contains(box, want) {
				t.Errorf("%q: the box has no %q:\n%s", c.format, want, box)
			}
		}
		// The log's next sibling: app/action.js finds it there.
		if !regexp.MustCompile(`<div id="log-item-mp4"[^>]*></div>\s*<div class="hidden[^"]*" data-slow-start`).MatchString(out) {
			t.Errorf("%q: the box is not right after the card's log", c.format)
		}
	}
}
