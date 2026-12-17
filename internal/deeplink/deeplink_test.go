package deeplink

import (
	"net/url"
	"path/filepath"
	"testing"
)

func TestParseEditorOpen(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "demo.txt")
	raw := "quickdock://editor/open?" + url.Values{"path": {abs}}.Encode()
	req, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", raw, err)
	}
	if req.Action != "open_editor" {
		t.Fatalf("action = %q, want open_editor", req.Action)
	}
	if got := req.Params["path"]; got != filepath.Clean(abs) {
		t.Fatalf("path = %q, want %q", got, filepath.Clean(abs))
	}
}

func TestParseEditorRejectsBadPath(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "demo.txt")
	cases := []string{
		"quickdock://editor/open",
		"quickdock://editor/open?path=",
		"quickdock://editor/open?path=relative.txt",
		"quickdock://editor/open?path=" + url.QueryEscape(abs+string(filepath.Separator)+".."+string(filepath.Separator)+"x.txt"),
		"quickdock://editor/delete?path=" + url.QueryEscape(abs),
	}
	for _, raw := range cases {
		if req, err := Parse(raw); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", raw, req)
		}
	}
}
