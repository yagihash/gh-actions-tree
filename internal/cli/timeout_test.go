package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// toServer sends every request to a test server, whatever host it names.
type toServer struct{ to *url.URL }

func (s toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = s.to.Scheme, s.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// A server that takes the request and then sends nothing, or stops in the middle of its
// answer, must not hold the run for ever.
func TestRequestTimesOut(t *testing.T) {
	old := requestTimeout
	requestTimeout = 100 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })

	release := make(chan struct{})
	handlers := map[string]http.HandlerFunc{
		"no answer": func(w http.ResponseWriter, r *http.Request) { <-release },
		"answer cut short": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "1000")
			w.Write([]byte(`{"default_branch":`))
			w.(http.Flusher).Flush()
			<-release
		},
	}
	var servers []*httptest.Server
	t.Cleanup(func() {
		close(release)
		for _, s := range servers {
			s.Close()
		}
	})
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			servers = append(servers, srv)
			to, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			var o, e bytes.Buffer
			done := make(chan int, 1)
			start := time.Now()
			go func() {
				done <- Run([]string{"--json", "--repo", "example/app"}, Env{Stdout: &o, Stderr: &e, Version: "test", Transport: toServer{to}})
			}()
			select {
			case code := <-done:
				if code != exitFailure || o.Len() != 0 {
					t.Errorf("exit = %d, stdout = %q", code, o.String())
				}
				// How net/http words the timeout depends on where the request was when it came.
				if !strings.HasPrefix(e.String(), "GitHub API error (not a problem of the dependencies): ") {
					t.Errorf("stderr = %q", e.String())
				}
				if strings.Count(e.String(), "\n") != 1 {
					t.Errorf("the error is not one line: %q", e.String())
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("the run still waits after %v", time.Since(start))
			}
		})
	}
}
