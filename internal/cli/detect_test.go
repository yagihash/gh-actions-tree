package cli

import "testing"

func TestAsciiFor(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		goos string
		want bool
	}{
		{"none set", nil, "linux", false},
		{"utf-8 LANG", map[string]string{"LANG": "en_US.UTF-8"}, "linux", false},
		{"utf8 spelling", map[string]string{"LANG": "C.utf8"}, "linux", false},
		{"C locale", map[string]string{"LANG": "C"}, "linux", true},
		{"LC_ALL wins over LANG", map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, "linux", true},
		{"LC_ALL utf-8 wins over LANG", map[string]string{"LC_ALL": "en_US.UTF-8", "LANG": "C"}, "darwin", false},
		{"LC_CTYPE before LANG", map[string]string{"LC_CTYPE": "POSIX", "LANG": "en_US.UTF-8"}, "linux", true},
		{"empty skipped", map[string]string{"LC_ALL": "", "LANG": "ja_JP.eucJP"}, "linux", true},
		{"windows always unicode", map[string]string{"LANG": "C"}, "windows", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := asciiFor(func(k string) string { return tt.env[k] }, tt.goos); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// Not a terminal under go test, so color must be off whatever the environment says.
func TestDetectColorOffWhenNotATerminal(t *testing.T) {
	t.Setenv("GH_FORCE_TTY", "")
	t.Setenv("CLICOLOR_FORCE", "")
	if color, _ := Detect(func(string) string { return "" }); color {
		t.Error("color on without a terminal")
	}
}
