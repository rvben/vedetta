package api

import (
	"fmt"
	"strings"
)

// Licenses returns the license texts of everything embedded in the binary:
// Vedetta itself, the Go modules, and the web libraries and font.
func Licenses() ([]byte, error) {
	out, err := staticFiles.ReadFile("static/licenses.txt")
	if err != nil {
		return nil, err
	}
	for _, web := range []struct{ name, file string }{
		{"hls.js", "static/lib/hls.LICENSE"},
		{"htmx", "static/lib/htmx.LICENSE"},
		{"Inter typeface", "static/inter-license.txt"},
	} {
		text, err := staticFiles.ReadFile(web.file)
		if err != nil {
			return nil, err
		}
		out = fmt.Appendf(out, "\n%s\n%s\n\n%s", strings.Repeat("=", 78), web.name, text)
	}
	return out, nil
}
