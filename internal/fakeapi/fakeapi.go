// Package fakeapi is an in-process fake of the part of the GitHub REST API that
// gh-actions-tree reads. It is an http.RoundTripper, so it can be injected into
// go-gh's ClientOptions.Transport; nothing listens on a port.
//
// The data comes from layers (file systems). A layer holds
// repos/<owner>/<repo>/{repo.json,refs.yml,files/<commit>/<path>}. The first
// layer that has a file wins; directory listings are the union of all layers.
// See testdata/README.md for the layout.
package fakeapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Request is one request the transport received.
type Request struct {
	Method string
	Path   string // path and query, for example /repos/o/r/contents/a.yml?ref=...
	// Throttled is set when the fake refused the request with a 429; sending it again is not a repeat.
	Throttled bool
}

// Transport serves the fake API and records every request.
type Transport struct {
	layers []fs.FS

	mu        sync.Mutex
	requests  []Request
	rng       *rand.Rand    // set by Delays
	maxDelay  time.Duration // set by Delays
	throttled map[string]bool
}

// Delays makes every response late by a random time of up to max, drawn from seed.
// Requests sent together then finish in an order that depends on the seed, not on
// the order they were sent.
func (t *Transport) Delays(seed int64, max time.Duration) *Transport {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rng, t.maxDelay = rand.New(rand.NewSource(seed)), max
	return t
}

func (t *Transport) delay() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rng == nil || t.maxDelay <= 0 {
		return 0
	}
	return time.Duration(t.rng.Int63n(int64(t.maxDelay)))
}

// firstRequest reports whether this is the first request to dir.
func (t *Transport) firstRequest(dir string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.throttled == nil {
		t.throttled = map[string]bool{}
	}
	first := !t.throttled[dir]
	t.throttled[dir] = true
	return first
}

// New returns a Transport that reads from the layers, highest priority first.
func New(layers ...fs.FS) *Transport { return &Transport{layers: layers} }

// Requests returns a copy of the requests received so far, in order.
func (t *Transport) Requests() []Request {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Request(nil), t.requests...)
}

// Repeated returns the requests received more than once, each once, in the
// order of their first occurrence.
func (t *Transport) Repeated() []Request {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[Request]int{}
	var out []Request
	for _, r := range t.requests {
		if r.Throttled {
			continue
		}
		seen[r]++
		if seen[r] == 2 {
			out = append(out, r)
		}
	}
	return out
}

type refs struct {
	Tags      map[string]string `yaml:"tags"`
	Heads     map[string]string `yaml:"heads"`
	Annotated map[string]struct {
		TagSHA string `yaml:"tag_sha"`
		Commit string `yaml:"commit"`
	} `yaml:"annotated"`
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.requests = append(t.requests, Request{Method: req.Method, Path: req.URL.RequestURI()})
	n := len(t.requests) - 1
	t.mu.Unlock()

	time.Sleep(t.delay())
	status, body := http.StatusNotFound, any(map[string]string{"message": "Not Found"})
	if req.Method == http.MethodGet {
		if s, b, ok := t.route(req); ok {
			status, body = s, b
		}
	}
	if status == http.StatusTooManyRequests {
		t.mu.Lock()
		t.requests[n].Throttled = true
		t.mu.Unlock()
	}
	var data []byte
	switch b := body.(type) {
	case []byte:
		data = b
	default:
		data, _ = json.Marshal(b)
	}
	h := http.Header{"Content-Type": {"application/json; charset=utf-8"}}
	if _, raw := body.([]byte); raw && status == http.StatusOK && wantsRaw(req) {
		h.Set("Content-Type", "application/vnd.github.raw+json")
	}
	if status == http.StatusTooManyRequests {
		h.Set("Retry-After", "0")
	}
	if m, ok := body.(map[string]string); ok && status == http.StatusForbidden && m["message"] == rateLimitMessage {
		h.Set("X-RateLimit-Remaining", "0")
		h.Set("X-RateLimit-Reset", "4102444800")
	}
	return &http.Response{
		Status:        http.StatusText(status),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(data)),
		ContentLength: int64(len(data)),
		Request:       req,
	}, nil
}

// rateLimitMessage is the message of the 403 of an exhausted primary rate limit; only
// that 403 carries the rate limit headers.
const rateLimitMessage = "API rate limit exceeded"

func wantsRaw(req *http.Request) bool {
	return strings.Contains(req.Header.Get("Accept"), "raw")
}

// route returns ok=false when nothing matches (a 404).
func (t *Transport) route(req *http.Request) (int, any, bool) {
	parts := strings.SplitN(strings.TrimPrefix(req.URL.Path, "/"), "/", 4)
	if len(parts) < 3 || parts[0] != "repos" {
		return 0, nil, false
	}
	dir := path.Join("repos", strings.ToLower(parts[1]), strings.ToLower(parts[2]))
	if _, ok := t.read(path.Join(dir, "rate_limited")); ok {
		return http.StatusForbidden, map[string]string{"message": rateLimitMessage}, true
	}
	if b, ok := t.read(path.Join(dir, "refuses.json")); ok {
		var r struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(b, &r); err != nil || r.Status < 400 || r.Status > 599 {
			return http.StatusInternalServerError, map[string]string{"message": "fakeapi: " + dir + "/refuses.json needs a status from 400 to 599 and a message"}, true
		}
		return r.Status, map[string]string{"message": r.Message}, true
	}
	if _, ok := t.read(path.Join(dir, "throttle_always")); ok {
		return http.StatusTooManyRequests, map[string]string{"message": "You have exceeded a secondary rate limit"}, true
	}
	if _, ok := t.read(path.Join(dir, "throttle_once")); ok && t.firstRequest(dir) {
		return http.StatusTooManyRequests, map[string]string{"message": "You have exceeded a secondary rate limit"}, true
	}
	rest := ""
	if len(parts) == 4 {
		rest = parts[3]
	}
	if _, ok := t.read(path.Join(dir, "empty")); ok && rest != "" {
		// A repository without a commit: GitHub has no git data to answer from.
		if strings.HasPrefix(rest, "contents/") {
			return http.StatusNotFound, map[string]string{"message": "This repository is empty."}, true
		}
		return http.StatusConflict, map[string]string{"message": "Git Repository is empty."}, true
	}
	switch {
	case rest == "":
		b, ok := t.read(path.Join(dir, "repo.json"))
		if ok && !validRepoJSON(b) {
			return http.StatusInternalServerError, map[string]string{"message": "fakeapi: " + dir + "/repo.json is not valid JSON"}, true
		}
		return http.StatusOK, json.RawMessage(b), ok
	case strings.HasPrefix(rest, "commits/"):
		sha, ok, err := t.resolveCommit(dir, strings.TrimPrefix(rest, "commits/"))
		if err != nil {
			return refsError(err)
		}
		return http.StatusOK, map[string]string{"sha": sha}, ok
	case strings.HasPrefix(rest, "git/ref/tags/"):
		return t.gitRef(dir, "tags", strings.TrimPrefix(rest, "git/ref/tags/"))
	case strings.HasPrefix(rest, "git/ref/heads/"):
		return t.gitRef(dir, "heads", strings.TrimPrefix(rest, "git/ref/heads/"))
	case strings.HasPrefix(rest, "git/tags/"):
		want := strings.TrimPrefix(rest, "git/tags/")
		r, err := t.refs(dir)
		if err != nil {
			return refsError(err)
		}
		for _, a := range r.Annotated {
			if a.TagSHA == want {
				return http.StatusOK, gitObject("", "commit", a.Commit), true
			}
		}
	case strings.HasPrefix(rest, "contents/"):
		return t.contents(req, dir, strings.TrimPrefix(rest, "contents/"))
	}
	return 0, nil, false
}

func gitObject(ref, typ, sha string) map[string]any {
	m := map[string]any{"object": map[string]string{"type": typ, "sha": sha}, "sha": sha}
	if ref != "" {
		m["ref"] = ref
	}
	return m
}

func (t *Transport) gitRef(dir, kind, name string) (int, any, bool) {
	r, err := t.refs(dir)
	if err != nil {
		return refsError(err)
	}
	full := "refs/" + kind + "/" + name
	if kind == "heads" {
		sha, ok := r.Heads[name]
		return http.StatusOK, gitObject(full, "commit", sha), ok
	}
	if a, ok := r.Annotated[name]; ok {
		return http.StatusOK, gitObject(full, "tag", a.TagSHA), true
	}
	sha, ok := r.Tags[name]
	return http.StatusOK, gitObject(full, "commit", sha), ok
}

// resolveCommit mimics GET /commits/{ref}: a branch, then an annotated tag, then a
// tag, then a known commit (GitHub prefers the branch when both exist).
func (t *Transport) resolveCommit(dir, ref string) (string, bool, error) {
	r, err := t.refs(dir)
	if err != nil {
		return "", false, err
	}
	if sha, ok := r.Heads[ref]; ok {
		return sha, true, nil
	}
	if a, ok := r.Annotated[ref]; ok {
		return a.Commit, true, nil
	}
	if sha, ok := r.Tags[ref]; ok {
		return sha, true, nil
	}
	if sha40.MatchString(ref) && t.isDir(path.Join(dir, "files", ref)) {
		return ref, true, nil
	}
	return "", false, nil
}

func (t *Transport) contents(req *http.Request, dir, p string) (int, any, bool) {
	p = strings.TrimSuffix(p, "/")
	commit := req.URL.Query().Get("ref")
	// The tool must read at a resolved commit, so a moving ref is not served.
	if !sha40.MatchString(commit) || strings.Contains(p, "..") {
		return 0, nil, false
	}
	full := path.Join(dir, "files", commit, p)
	if p != "" && !t.isDir(full) {
		b, ok := t.read(full)
		if !ok {
			return 0, nil, false
		}
		if wantsRaw(req) {
			return http.StatusOK, b, true
		}
		return http.StatusOK, map[string]any{
			"type": "file", "name": path.Base(p), "path": p, "encoding": "base64",
			"content": base64.StdEncoding.EncodeToString(b),
		}, true
	}
	seen := map[string]string{}
	for _, l := range t.layers {
		es, _ := fs.ReadDir(l, full)
		for _, e := range es {
			typ := "file"
			if e.IsDir() {
				typ = "dir"
			}
			seen[e.Name()] = typ
		}
	}
	if len(seen) == 0 {
		return 0, nil, false
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	list := []map[string]string{}
	for _, n := range names {
		list = append(list, map[string]string{"type": seen[n], "name": n, "path": path.Join(p, n)})
	}
	return http.StatusOK, list, true
}

// refsError is the answer for a broken refs.yml: a test-data mistake must not
// look like a missing ref (404).
func refsError(err error) (int, any, bool) {
	return http.StatusInternalServerError, map[string]string{"message": err.Error()}, true
}

// validRepoJSON is the one decision on what a repo.json may hold: any valid JSON,
// which the transport serves as it is.
func validRepoJSON(b []byte) bool { return json.Valid(b) }

// parseRefs reads a refs.yml strictly: an unknown key or a second YAML document
// is an error.
func parseRefs(b []byte) (refs, error) {
	var r refs
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil && err != io.EOF {
		return refs{}, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return refs{}, fmt.Errorf("refs.yml must hold exactly one YAML document")
	}
	return r, nil
}

func (t *Transport) refs(dir string) (refs, error) {
	b, ok := t.read(path.Join(dir, "refs.yml"))
	if !ok {
		return refs{}, nil
	}
	r, err := parseRefs(b)
	if err != nil {
		return refs{}, fmt.Errorf("fakeapi: %s/refs.yml: %w", dir, err)
	}
	return r, nil
}

func (t *Transport) read(name string) ([]byte, bool) {
	for _, l := range t.layers {
		if b, err := fs.ReadFile(l, name); err == nil {
			return b, true
		}
	}
	return nil, false
}

func (t *Transport) isDir(name string) bool {
	for _, l := range t.layers {
		if st, err := fs.Stat(l, name); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}
