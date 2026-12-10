package util

import "testing"

func TestMaskSensitivePath(t *testing.T) {
	cases := map[string]string{
		"/ag/secret/v1internal:loadCodeAssist": "/ag/<key>/v1internal:loadCodeAssist",
		"/ag/secret":                           "/ag/<key>",
		"/v1/messages":                         "/v1/messages",
		"/agent/x":                             "/agent/x",
	}
	for in, want := range cases {
		if got := MaskSensitivePath(in); got != want {
			t.Errorf("MaskSensitivePath(%q) = %q, want %q", in, got, want)
		}
	}
}
