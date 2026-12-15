package jwlfile

import "testing"

func TestUnpaddedHex(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"no small byte", "1f2e3d4c", "1f2e3d4c"},
		{"0x0a loses its zero", "a9140acd", "a914acd"},
		{"0x00 becomes one zero", "ff00ff", "ff0ff"},
		{"leading small byte", "0123", "123"},
		{"all small", "000102", "012"},
		{"upper case input", "A9140ACD", "a914acd"},
		{"not hex stays", "xyz", "xyz"},
		{"odd length stays", "abc", "abc"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		if got := UnpaddedHex(tc.in); got != tc.want {
			t.Errorf("%s: UnpaddedHex(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestMatchesMediaHash(t *testing.T) {
	// digest of a real-world shape: one byte below 0x10 (…a9 14 0a cd…)
	const sum = "3031cbd6d4bab04fcc51762be7a9140acd2bf0d0815f2f2c432e56707e4b6c85"
	const unpadded = "3031cbd6d4bab04fcc51762be7a914acd2bf0d0815f2f2c432e56707e4b6c85"
	tests := []struct {
		name           string
		sum, delivered string
		want           bool
	}{
		{"regular notation", sum, sum, true},
		{"unpadded notation", sum, unpadded, true},
		{"upper case", sum, "3031CBD6D4BAB04FCC51762BE7A914ACD2BF0D0815F2F2C432E56707E4B6C85", true},
		{"other file", sum, "4031cbd6d4bab04fcc51762be7a914acd2bf0d0815f2f2c432e56707e4b6c85", false},
		{"truncated", sum, unpadded[:40], false},
		{"empty delivered", sum, "", false},
		{"empty sum", "", "", false},
	}
	for _, tc := range tests {
		if got := MatchesMediaHash(tc.sum, tc.delivered); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
