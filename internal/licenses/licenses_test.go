package licenses

import (
	"errors"
	"testing"
	"testing/fstest"
)

func TestRender(t *testing.T) {
	fsys := fstest.MapFS{
		"LICENSE":                                              {Data: []byte("MIT project\n")},
		"THIRD_PARTY_LICENSES/go/LICENSE":                      {Data: []byte("Go license\n")},
		"THIRD_PARTY_LICENSES/go/PATENTS":                      {Data: []byte("Go patents\n")},
		"THIRD_PARTY_LICENSES/github.com/a/b@v1.2.3/LICENSE":   {Data: []byte("A license")},
		"THIRD_PARTY_LICENSES/github.com/a/b@v1.2.3/NOTICE.md": {Data: []byte("A notice")},
	}
	want := "MIT project\n" +
		"\n==== github.com/a/b@v1.2.3 ====\n\nA license\n\nA notice\n" +
		"\n==== go ====\n\nGo license\n\nGo patents\n"
	got, err := render(fsys)
	if err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	again, _ := render(fsys)
	if again != got {
		t.Error("two renders differ")
	}
}

func TestRenderWithoutThirdParty(t *testing.T) {
	got, err := render(fstest.MapFS{"LICENSE": {Data: []byte("MIT")}})
	if err != nil || got != "MIT\n" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPlaceholderBuildHasNoLicenses(t *testing.T) {
	// Holds for a development build; the release script removes what it embedded before it ends.
	if _, err := Text(); !errors.Is(err, ErrNotAvailable) {
		t.Errorf("err = %v, want ErrNotAvailable", err)
	}
}
