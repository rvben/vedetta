package api

import (
	"io/fs"
	"strings"
	"testing"
)

func TestDoorbellAnswerSurfaceShipsItsInteractionContract(t *testing.T) {
	html, err := fs.ReadFile(staticFiles, "static/doorbell-answer.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	for _, required := range []string{
		`id="doorstep-video"`, `id="doorstep-snapshot"`, `id="doorstep-listen"`,
		`id="doorstep-talk"`, `id="doorstep-end"`, `id="doorstep-listen-label"`, `id="doorstep-manual"`,
		`id="doorstep-ended-action"`, `aria-live="polite"`,
		`src="/livevideo.js"`, `src="/doorbell-answer-state.js"`, `src="/doorbell-answer.js"`, `href="/doorbell-answer.css"`,
	} {
		if !strings.Contains(page, required) {
			t.Errorf("doorbell answer page missing %s", required)
		}
	}
	if strings.Contains(page, "<script>") {
		t.Fatal("doorbell answer page must not require an inline script")
	}
}
