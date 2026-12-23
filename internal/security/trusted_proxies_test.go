package security

import (
	"slices"
	"testing"
)

// The entries the middleware drops are exactly the ones reported.
func TestInvalidTrustedProxies(t *testing.T) {
	got := InvalidTrustedProxies([]string{
		"10.0.0.1", " 10.0.0.0/8 ", "::1", "fd00::/8", "::ffff:10.0.0.0/104",
		"proxy.lan", "10.0.0.1:80", "10.0.0.0/33", "",
	})
	want := []string{"proxy.lan", "10.0.0.1:80", "10.0.0.0/33", ""}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := InvalidTrustedProxies(nil); len(got) != 0 {
		t.Errorf("no entries: got %q", got)
	}
}
