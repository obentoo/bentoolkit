package registry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplacePatchedText(t *testing.T) {
	for name, tc := range map[string]struct {
		in, want string
	}{
		"single line": {
			in:   "[\"a/b\"]\npatched = \"old text\"\nversion = \"1\"\n",
			want: "[\"a/b\"]\npatched = \"new text\"\nversion = \"1\"\n",
		},
		"block": {
			in:   "[\"a/b\"]\npatched = \"\"\"\nold text\n\"\"\"\n",
			want: "[\"a/b\"]\npatched = \"\"\"\nnew text\n\"\"\"\n",
		},
		"other text is left alone": {
			in:   "[\"a/b\"]\npatched = \"old text, and more\"\n",
			want: "[\"a/b\"]\npatched = \"old text, and more\"\n",
		},
		"another record is left alone": {
			in:   "[\"a/c\"]\npatched = \"old text\"\n",
			want: "[\"a/c\"]\npatched = \"old text\"\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			overlay := t.TempDir()
			path := filepath.Join(overlay, ".autoupdate", "packages.toml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.in), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := ReplacePatchedText(overlay, "a/b", "old text", "new text"); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}
