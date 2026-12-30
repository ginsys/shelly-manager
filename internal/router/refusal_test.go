package router

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// A refusal that repeats what the request carried, or names the router, passes none of it on.
func TestRefusalHidesTheCredentialAndTheRouter(t *testing.T) {
	c := &Client{key: "made-up-key", secret: "made-up-secret", base: &url.URL{Scheme: "https", Host: "router.example.test"}}
	sent := base64.StdEncoding.EncodeToString([]byte(c.key + ":" + c.secret))
	text, err := json.Marshal("Basic " + sent + " refused by Router.Example.TEST")
	if err != nil {
		t.Fatal(err)
	}
	got := c.refusal(map[string]json.RawMessage{"reservation": text})
	if strings.Contains(got, sent) || strings.Contains(strings.ToLower(got), "router.example.test") {
		t.Errorf("refusal() = %q", got)
	}
}
