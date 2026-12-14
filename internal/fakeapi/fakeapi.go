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
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Request is one request the transport received.
type Request struct {
	Method string
	Path   string // path and query, for example /repos/o/r/contents/a.yml?ref=...
}

// Transport serves the fake API and records every request.
type Transport struct {
	layers []fs.FS

	mu       sync.Mutex
	requests []Request
}

// New returns a Transport that reads from the layers, highest priority first.
func New(layers ...fs.FS) *Transport { return &Transport{layers: layers} }

// Requests returns a copy of the requests received so far, in order.
func (t *Transport) Requests() []Request {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Request(nil), t.requests...)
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
	t.requests = append(t.requests, Request{req.Method, req.URL.RequestURI()})
	t.mu.Unlock()

	status, body := http.StatusNotFound, any(map[string]string{"message": "Not Found"})
	if req.Method == http.MethodGet {
		if s, b, ok := t.route(req); ok {
			status, body = s, b
		}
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
	if status == http.StatusForbidden {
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
		return http.StatusForbidden, map[string]string{"message": "API rate limit exceeded"}, true
	}
	rest := ""
	if len(parts) == 4 {
		rest = parts[3]
	}
	switch {
	case rest == "":
		b, ok := t.read(path.Join(dir, "repo.json"))
		return http.StatusOK, json.RawMessage(b), ok
	case strings.HasPrefix(rest, "commits/"):
		sha, ok := t.resolveCommit(dir, strings.TrimPrefix(rest, "commits/"))
		return http.StatusOK, map[string]string{"sha": sha}, ok
	case strings.HasPrefix(rest, "git/ref/tags/"):
		return t.gitRef(dir, "tags", strings.TrimPrefix(rest, "git/ref/tags/"))
	case strings.HasPrefix(rest, "git/ref/heads/"):
		return t.gitRef(dir, "heads", strings.TrimPrefix(rest, "git/ref/heads/"))
	case strings.HasPrefix(rest, "git/tags/"):
		want := strings.TrimPrefix(rest, "git/tags/")
		for _, a := range t.refs(dir).Annotated {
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
	r := t.refs(dir)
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
func (t *Transport) resolveCommit(dir, ref string) (string, bool) {
	r := t.refs(dir)
	if sha, ok := r.Heads[ref]; ok {
		return sha, true
	}
	if a, ok := r.Annotated[ref]; ok {
		return a.Commit, true
	}
	if sha, ok := r.Tags[ref]; ok {
		return sha, true
	}
	if sha40.MatchString(ref) && t.isDir(path.Join(dir, "files", ref)) {
		return ref, true
	}
	return "", false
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

func (t *Transport) refs(dir string) refs {
	var r refs
	if b, ok := t.read(path.Join(dir, "refs.yml")); ok {
		_ = yaml.Unmarshal(b, &r)
	}
	return r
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
