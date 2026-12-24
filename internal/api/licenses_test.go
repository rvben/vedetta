package api

import (
	"io/fs"
	"path"
	"strings"
	"testing"
)

func TestLicensesCoverEverythingEmbedded(t *testing.T) {
	text, err := Licenses()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\nVedetta\n", "\nThe Go standard library and runtime\n",
		"\ngithub.com/pion/webrtc/v4\n", "\nmodernc.org/sqlite\n", // one early and one late module
		"\nhls.js\n", "\nhtmx\n", "\nInter typeface\n",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("licenses do not list %q", strings.TrimSpace(want))
		}
	}

	// Every vendored library and font needs a license in the output.
	covered := map[string]string{
		"static/lib/hls.min.js": "hls.js", "static/lib/htmx.min.js": "htmx", "static/inter.woff2": "Inter typeface",
	}
	err = fs.WalkDir(staticFiles, "static", func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		vendored := path.Dir(file) == "static/lib" && path.Ext(file) != ".LICENSE" || path.Ext(file) == ".woff2"
		if vendored && covered[file] == "" {
			t.Errorf("%s has no license in Licenses()", file)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
