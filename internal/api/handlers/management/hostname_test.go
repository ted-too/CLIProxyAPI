package management

import "testing"

func TestShortHostname(t *testing.T) {
	cases := map[string]string{
		"edge-1":                 "edge-1",
		"edge-1.tail1234.ts.net": "edge-1",
		"  box  ":                "box",
		"bad name":               "",
		"caf\u00e9":              "",
		"":                       "",
	}
	for in, want := range cases {
		if got := shortHostname(in); got != want {
			t.Errorf("shortHostname(%q) = %q, want %q", in, got, want)
		}
	}
}
