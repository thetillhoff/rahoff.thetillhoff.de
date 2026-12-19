package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestMailtoURLCarriesSubjectAndBody(t *testing.T) {
	u, err := url.Parse(string(mailtoURL("a@b.de", "Anfrage: Ring", "Link: https://x.de/ring")))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("subject") != "Anfrage: Ring" || q.Get("body") != "Link: https://x.de/ring" {
		t.Fatalf("got %v", q)
	}
	if strings.Contains(u.RawQuery, "+") {
		t.Fatalf("plus sign in %q", u.RawQuery)
	}
}
