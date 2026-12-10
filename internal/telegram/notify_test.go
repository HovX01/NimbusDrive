package telegram

import "testing"

func TestNormalizePeerID(t *testing.T) {
	cases := []struct {
		in, want int64
	}{
		{0, 0},
		{1234567890, 1234567890},
		{-1001234567890, 1234567890}, // Bot-API supergroup/channel style
		{-7654321, 7654321},          // Bot-API basic-group style
	}
	for _, tc := range cases {
		if got := normalizePeerID(tc.in); got != tc.want {
			t.Errorf("normalizePeerID(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
