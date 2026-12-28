package main

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func testPolicy(t *testing.T) (fs.FS, string) {
	t.Helper()
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := contentPolicy(sub)
	if err != nil {
		t.Fatal(err)
	}
	return sub, policy
}

func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	sub, policy := testPolicy(t)
	h := withHardening(policy, http.FileServer(http.FS(sub)))
	for _, path := range []string{"/", "/admin.html", "/app.js", "/missing"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		for name, want := range map[string]string{
			"X-Frame-Options":         "DENY",
			"X-Content-Type-Options":  "nosniff",
			"Content-Security-Policy": policy,
		} {
			if got := w.Header().Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", path, name, got, want)
			}
		}
	}
}

// The policy blocks what it does not hash: an inline script written with an
// attribute, or an on… handler, would silently stop working.
func TestPagesOnlyUseScriptsThePolicyAllows(t *testing.T) {
	sub, policy := testPolicy(t)
	if strings.Contains(policy, "script-src 'self' 'unsafe-inline'") || !strings.Contains(policy, "'sha256-") {
		t.Fatalf("unexpected script policy: %s", policy)
	}
	tag := regexp.MustCompile(`<script[^>]*>`)
	allowed := regexp.MustCompile(`^<script( src="/[^"]+")?>$`)
	handler := regexp.MustCompile("[\\s\"'`]on[a-z]+=[\"']")
	err := fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !(strings.HasSuffix(path, ".html") || strings.HasSuffix(path, ".js")) {
			return err
		}
		b, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		if m := handler.Find(b); m != nil {
			t.Errorf("%s: inline handler %q is blocked by the policy", path, m)
		}
		if strings.HasSuffix(path, ".html") {
			for _, s := range tag.FindAllString(string(b), -1) {
				if !allowed.MatchString(s) {
					t.Errorf("%s: %s is blocked by the policy", path, s)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRequestBodiesAreBounded(t *testing.T) {
	h := withHardening("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	}))
	for _, tc := range []struct {
		path string
		size int
		want int
	}{
		{"/api/v1/auth/login", maxJSONBytes, 200},
		{"/api/v1/auth/login", maxJSONBytes + 1, 413},
		{"/api/v1/ingest", maxJSONBytes + 1, 200},
		{"/api/v1/admin/update/upload", maxJSONBytes + 1, 200},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", tc.path, strings.NewReader(strings.Repeat("x", tc.size))))
		if w.Code != tc.want {
			t.Errorf("%s with %d bytes: %d, want %d", tc.path, tc.size, w.Code, tc.want)
		}
	}
}
