package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// What a target requests over HTTP can carry a credential in its query string,
// and the site promises masked addresses on every public surface. The tree is
// one of them even though no public page reads it.
func TestPublicTreeKeepsPathsAndAddressesPrivate(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cat, _ := store.CreateCategory("c", "C", "C", true)
	for _, tg := range []Target{
		{Slug: "open", Host: "example.net", Port: 443, Proto: "http", HTTPPath: "/health?token=s3cret", HTTPScheme: "https"},
		{Slug: "hidden", Host: "example.org", Port: 8443, Proto: "http", HTTPPath: "/health?token=s3cret", HTTPScheme: "https", HideHost: true},
		{Slug: "literal", Host: "192.0.2.77", Proto: "icmp", PinIP: "192.0.2.77"},
	} {
		tg.CategoryID, tg.Title, tg.Public, tg.Enabled = cat, tg.Slug, true, true
		tg.IntervalS, tg.Packets, tg.SpacingMs, tg.TimeoutMs = 60, 10, 100, 1000
		if _, err := store.CreateTarget(&tg); err != nil {
			t.Fatal(err)
		}
	}
	treeCache.Lock()
	treeCache.data = nil
	treeCache.Unlock()
	a := &API{store: store, token: "secret", probeID: 1}
	get := func(bearer string) string {
		r := httptest.NewRequest("GET", "/api/v1/tree", nil)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		a.tree(w, r)
		return w.Body.String()
	}

	body := get("")
	for _, private := range []string{"s3cret", "http_path", "example.org", "8443", "192.0.2.77"} {
		if strings.Contains(body, private) {
			t.Errorf("the public tree exposes %q", private)
		}
	}
	for _, public := range []string{"example.net", "192.0.XXX.XXX", `"slug":"hidden"`} {
		if !strings.Contains(body, public) {
			t.Errorf("the public tree lost %q", public)
		}
	}
	if body := get("secret"); !strings.Contains(body, "/health?token=s3cret") || !strings.Contains(body, "192.0.2.77") {
		t.Error("an authenticated caller must still see the path and the address")
	}

	// Turning masking off takes effect at once, not when the cache expires.
	site := store.Site()
	site.MaskAddresses = false
	if err := store.SetSite(site); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get(""), "192.0.2.77") {
		t.Error("the public tree still masks after masking was turned off")
	}
}
