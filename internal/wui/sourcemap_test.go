package wui

import (
	"io/fs"
	"strings"
	"testing"
)

// The shipped page carries no source map: no .map file is embedded and no
// script names one (web/build.sh bundles without --sourcemap).
func TestThePageHasNoSourceMap(t *testing.T) {
	err := fs.WalkDir(Files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if strings.HasSuffix(name, ".map") {
			t.Errorf("%s is embedded", name)
		}
		if strings.HasSuffix(name, ".js") {
			data, err := fs.ReadFile(Files, name)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), "sourceMappingURL") {
				t.Errorf("%s names a source map", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
