package fakeapi

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	c1 = "1000000000000000000000000000000000000001"
	c2 = "1000000000000000000000000000000000000002"
	t1 = "3000000000000000000000000000000000000001"
)

func fixture() (*Transport, *http.Client) {
	hi := fstest.MapFS{
		"repos/o/r/repo.json": {Data: []byte(`{"default_branch":"main"}`)},
		"repos/o/r/refs.yml": {Data: []byte("tags:\n  v1: " + c1 + "\nheads:\n  main: " + c2 +
			"\n  release/x: " + c1 + "\nannotated:\n  v2:\n    tag_sha: " + t1 + "\n    commit: " + c2 + "\n")},
		"repos/o/r/files/" + c1 + "/a/action.yml": {Data: []byte("name: a\n")},
		"repos/o/limited/rate_limited":            {Data: []byte("")},
		"repos/o/blocked/refuses.json":            {Data: []byte(`{"status": 451, "message": "Repository unavailable due to DMCA takedown."}`)},
		"repos/o/disabled/refuses.json":           {Data: []byte(`{"status": 403, "message": "Repository access blocked"}`)},
		"repos/o/badmarker/refuses.json":          {Data: []byte(`{"status": 200}`)},
		"repos/o/empty/repo.json":                 {Data: []byte(`{"default_branch":"main"}`)},
		"repos/o/empty/empty":                     {Data: []byte("")},
	}
	lo := fstest.MapFS{
		"repos/o/r/files/" + c1 + "/a/b.txt":      {Data: []byte("b")},
		"repos/o/r/files/" + c1 + "/a/action.yml": {Data: []byte("shadowed")},
	}
	tr := New(hi, lo)
	return tr, &http.Client{Transport: tr}
}

func get(t *testing.T, c *http.Client, url, accept string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "https://api.github.com"+url, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestRoutes(t *testing.T) {
	_, c := fixture()
	raw := "application/vnd.github.raw"
	tests := []struct {
		name, url, accept string
		status            int
		body              string // exact body, or "" to skip
		field, want       string // a JSON path "a.b" and its value
	}{
		{name: "repo", url: "/repos/o/r", status: 200, body: `{"default_branch":"main"}`},
		{name: "repo case-insensitive", url: "/repos/O/R", status: 200, body: `{"default_branch":"main"}`},
		{name: "missing repo", url: "/repos/o/none", status: 404, body: `{"message":"Not Found"}`},
		{name: "commit by branch", url: "/repos/o/r/commits/main", status: 200, field: "sha", want: c2},
		{name: "commit by tag", url: "/repos/o/r/commits/v1", status: 200, field: "sha", want: c1},
		{name: "commit by annotated tag", url: "/repos/o/r/commits/v2", status: 200, field: "sha", want: c2},
		{name: "commit by known sha", url: "/repos/o/r/commits/" + c1, status: 200, field: "sha", want: c1},
		{name: "commit by unknown sha", url: "/repos/o/r/commits/" + c2, status: 404},
		{name: "tag ref", url: "/repos/o/r/git/ref/tags/v1", status: 200, field: "object.type", want: "commit"},
		{name: "annotated tag ref", url: "/repos/o/r/git/ref/tags/v2", status: 200, field: "object.sha", want: t1},
		{name: "annotated tag object", url: "/repos/o/r/git/tags/" + t1, status: 200, field: "object.sha", want: c2},
		{name: "branch ref with slash", url: "/repos/o/r/git/ref/heads/release/x", status: 200, field: "object.sha", want: c1},
		{name: "missing tag ref", url: "/repos/o/r/git/ref/tags/main", status: 404},
		{name: "missing branch ref", url: "/repos/o/r/git/ref/heads/v1", status: 404},
		{name: "raw file from the first layer", url: "/repos/o/r/contents/a/action.yml?ref=" + c1, accept: raw, status: 200, body: "name: a\n"},
		{name: "file as json", url: "/repos/o/r/contents/a/b.txt?ref=" + c1, status: 200, field: "content", want: base64.StdEncoding.EncodeToString([]byte("b"))},
		{name: "directory is the union of layers", url: "/repos/o/r/contents/a?ref=" + c1, status: 200,
			body: `[{"name":"action.yml","path":"a/action.yml","type":"file"},{"name":"b.txt","path":"a/b.txt","type":"file"}]`},
		{name: "missing file", url: "/repos/o/r/contents/a/none.yml?ref=" + c1, status: 404},
		{name: "contents need a commit", url: "/repos/o/r/contents/a/action.yml?ref=main", status: 404},
		{name: "contents without ref", url: "/repos/o/r/contents/a/action.yml", status: 404},
		{name: "rate limited repo", url: "/repos/o/limited/commits/main", status: 403, body: `{"message":"API rate limit exceeded"}`},
		{name: "refused repo", url: "/repos/o/blocked/git/ref/tags/v1", status: 451, body: `{"message":"Repository unavailable due to DMCA takedown."}`},
		{name: "refused repo, contents", url: "/repos/o/blocked/contents/action.yml?ref=" + c1, status: 451},
		{name: "refused repo, itself", url: "/repos/o/blocked", status: 451},
		{name: "disabled repo", url: "/repos/o/disabled/commits/main", status: 403, body: `{"message":"Repository access blocked"}`},
		{name: "bad refuses.json", url: "/repos/o/badmarker", status: 500},
		{name: "empty repo, itself", url: "/repos/o/empty", status: 200, body: `{"default_branch":"main"}`},
		{name: "empty repo, ref", url: "/repos/o/empty/git/ref/tags/v1", status: 409, body: `{"message":"Git Repository is empty."}`},
		{name: "empty repo, commit", url: "/repos/o/empty/commits/main", status: 409},
		{name: "empty repo, contents", url: "/repos/o/empty/contents/action.yml?ref=" + c1, status: 404, body: `{"message":"This repository is empty."}`},
		{name: "unknown path", url: "/repos/o/r/issues", status: 404},
		{name: "not a repos path", url: "/user", status: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := get(t, c, tt.url, tt.accept)
			if status != tt.status {
				t.Fatalf("status = %d, want %d (%s)", status, tt.status, body)
			}
			if tt.body != "" && body != tt.body {
				t.Errorf("body = %s, want %s", body, tt.body)
			}
			if tt.field != "" {
				var m map[string]any
				if err := json.Unmarshal([]byte(body), &m); err != nil {
					t.Fatal(err)
				}
				var cur any = m
				for _, k := range splitDots(tt.field) {
					cur = cur.(map[string]any)[k]
				}
				if cur != tt.want {
					t.Errorf("%s = %v, want %s", tt.field, cur, tt.want)
				}
			}
		})
	}
}

func splitDots(s string) (out []string) {
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '.' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return
}

func TestNonGETIsNotFound(t *testing.T) {
	_, c := fixture()
	resp, err := c.Post("https://api.github.com/repos/o/r", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestRecordsRequestsAndIsRepeatable(t *testing.T) {
	tr, c := fixture()
	var first string
	for i := 0; i < 2; i++ {
		_, b := get(t, c, "/repos/o/r/commits/main", "")
		if i == 0 {
			first = b
		} else if b != first {
			t.Errorf("second answer %s differs from first %s", b, first)
		}
	}
	get(t, c, "/repos/o/r/contents/a/action.yml?ref="+c1, "")
	want := []Request{
		{Method: "GET", Path: "/repos/o/r/commits/main"},
		{Method: "GET", Path: "/repos/o/r/commits/main"},
		{Method: "GET", Path: "/repos/o/r/contents/a/action.yml?ref=" + c1},
	}
	if got := tr.Requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestMalformedRefsIsReportedNotNotFound(t *testing.T) {
	for name, files := range map[string]fstest.MapFS{
		"bad yaml":    {"repos/o/r/refs.yml": {Data: []byte("tags: [")}},
		"unknown key": {"repos/o/r/refs.yml": {Data: []byte("tagz:\n  v1: x\n")}},
		"bad repo":    {"repos/o/r/repo.json": {Data: []byte("{")}},
	} {
		t.Run(name, func(t *testing.T) {
			c := &http.Client{Transport: New(files)}
			for _, u := range []string{"commits/v1", "git/ref/tags/v1", "git/ref/heads/main", ""} {
				resp, err := c.Get("https://api.github.com/repos/o/r/" + u)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if (name == "bad repo") != (u == "") {
					continue
				}
				if resp.StatusCode != 500 || !strings.Contains(string(b), "fakeapi:") {
					t.Errorf("%q: status %d body %s, want 500 with a parse error", u, resp.StatusCode, b)
				}
			}
		})
	}
}

func TestRepeatedListsEachRepeatedRequestOnce(t *testing.T) {
	tr, c := fixture()
	get(t, c, "/repos/o/r/commits/main", "")
	get(t, c, "/repos/o/r/contents/a/action.yml?ref="+c1, "")
	if got := tr.Repeated(); len(got) != 0 {
		t.Fatalf("Repeated = %v, want none", got)
	}
	for i := 0; i < 2; i++ {
		get(t, c, "/repos/o/r/commits/main", "")
	}
	want := []Request{{Method: "GET", Path: "/repos/o/r/commits/main"}}
	if got := tr.Repeated(); !reflect.DeepEqual(got, want) {
		t.Errorf("Repeated = %v, want %v", got, want)
	}
}

// Only the 403 of an exhausted rate limit carries the rate limit headers: another 403
// must not look like one.
func TestOnlyTheRateLimitHasRateLimitHeaders(t *testing.T) {
	_, c := fixture()
	for url, want := range map[string]string{"/repos/o/limited/commits/main": "0", "/repos/o/disabled/commits/main": ""} {
		resp, err := c.Get("https://api.github.com" + url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := resp.Header.Get("X-RateLimit-Remaining"); resp.StatusCode != 403 || got != want {
			t.Errorf("%s: status %d, X-RateLimit-Remaining %q, want 403 and %q", url, resp.StatusCode, got, want)
		}
	}
}
