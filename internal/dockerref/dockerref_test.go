package dockerref

import (
	"errors"
	"strings"
	"testing"

	"github.com/yagihash/gh-actions-tree/internal/output"
)

var d64 = strings.Repeat("ab", 32)

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want Image
		pin  output.Pin
	}{
		{"alpine", Image{Registry: "docker.io", Name: "alpine"}, output.PinNone},
		{"alpine:3.19", Image{Registry: "docker.io", Name: "alpine", Tag: "3.19"}, output.PinTag},
		{"library/alpine:3", Image{Registry: "docker.io", Name: "library/alpine", Tag: "3"}, output.PinTag},
		{"alpine@sha256:" + d64, Image{Registry: "docker.io", Name: "alpine", Digest: "sha256:" + d64}, output.PinDigest},
		{"ghcr.io/o/img:1.2@sha256:" + d64, Image{Registry: "ghcr.io", Name: "ghcr.io/o/img", Tag: "1.2", Digest: "sha256:" + d64}, output.PinDigest},
		{"localhost:5000/a/b:tag@sha256:" + d64, Image{Registry: "localhost:5000", Name: "localhost:5000/a/b", Tag: "tag", Digest: "sha256:" + d64}, output.PinDigest},
		{"a/b__c.d-e", Image{Registry: "docker.io", Name: "a/b__c.d-e"}, output.PinNone},
		{"localhost:5000/img", Image{Registry: "localhost:5000", Name: "localhost:5000/img"}, output.PinNone},
		{"localhost:5000/img:v1", Image{Registry: "localhost:5000", Name: "localhost:5000/img", Tag: "v1"}, output.PinTag},
		{"localhost/img", Image{Registry: "localhost", Name: "localhost/img"}, output.PinNone},
		{"my.registry.io:443/a/b:t", Image{Registry: "my.registry.io:443", Name: "my.registry.io:443/a/b", Tag: "t"}, output.PinTag},
		{"o/img", Image{Registry: "docker.io", Name: "o/img"}, output.PinNone},
	}
	for _, tt := range tests {
		got, err := Parse(tt.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.in, err)
			continue
		}
		tt.want.Raw = tt.in
		if got != tt.want {
			t.Errorf("Parse(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
		if got.Pin() != tt.pin {
			t.Errorf("Parse(%q).Pin() = %v, want %v", tt.in, got.Pin(), tt.pin)
		}
	}
}

func TestParseExpressionIsDynamic(t *testing.T) {
	for _, in := range []string{"ghcr.io/o/img:${{matrix.v}}", "${{ inputs.image }}"} {
		got, err := Parse(in)
		if err != nil || !got.Dynamic || got.Pin() != output.PinNone {
			t.Errorf("Parse(%q) = %+v, %v; want a dynamic image with pin none", in, got, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		in     string
		reason Reason
	}{
		{"", ReasonEmpty},
		{"alpine@sha256:abc", ReasonBadDigest},
		{"alpine@sha512:" + d64, ReasonBadDigest},
		{"alpine@sha256:" + strings.ToUpper(d64), ReasonBadDigest},
		{"alpine@", ReasonBadDigest},
		{"alpine:", ReasonEmptyTag},
		{":1", ReasonEmptyName},
		{"@sha256:" + d64, ReasonEmptyName},
		{"a//b", ReasonEmptySegment},
		{"/a", ReasonEmptySegment},
		{"a@b@sha256:" + d64, ReasonBadName},
		{"Alpine", ReasonBadName},
		{"o/Img:1", ReasonBadName},
		{"a/b_", ReasonBadName},
		{"a/-b", ReasonBadName},
		{"a$b", ReasonBadName},
		{"bad_host.io:x/a", ReasonBadName},
		{"al pine", ReasonBadCharacter},
		{"alpine\x1b[31m", ReasonBadCharacter},
	}
	for _, tt := range tests {
		_, err := Parse(tt.in)
		var e *Error
		if !errors.As(err, &e) || e.Reason != tt.reason {
			t.Errorf("Parse(%q) error = %v, want reason %q", tt.in, err, tt.reason)
		}
		if e != nil && strings.Contains(e.Input, "\x1b") {
			t.Errorf("error input keeps a control character: %q", e.Input)
		}
	}
}

func TestParseUses(t *testing.T) {
	got, err := ParseUses("docker://alpine:3")
	if err != nil || got.Name != "alpine" || got.Tag != "3" {
		t.Fatalf("got %+v, %v", got, err)
	}
	_, err = ParseUses("alpine:3")
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonMissingScheme {
		t.Fatalf("error = %v, want missing scheme", err)
	}
	_, err = ParseUses("docker://alpine@sha256:abc")
	if err == nil || !strings.Contains(err.Error(), "docker://alpine@sha256:abc"[len("docker://"):]) {
		t.Fatalf("error = %v, want it to name the reference", err)
	}
}
