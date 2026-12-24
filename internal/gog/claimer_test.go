package gog

import (
	"testing"

	"github.com/sourcekris/ggClaim/internal/store"
)

func TestParseClaimResponse(t *testing.T) {
	cases := []struct {
		raw  string
		want store.GameStatus
	}{
		{`{}`, store.StatusClaimed},
		{`{"message":"Already claimed"}`, store.StatusInLibrary},
		{`{"message":"Unauthorized"}`, store.StatusLoginRequired},
		{`{"message":"Giveaway has ended"}`, store.StatusEnded},
		{`{"message":"Something else"}`, store.StatusFailed},
		{``, store.StatusFailed},
		{`<html>error</html>`, store.StatusFailed},
	}

	for _, tc := range cases {
		got, msg := ParseClaimResponse(tc.raw)
		if got != tc.want {
			t.Errorf("ParseClaimResponse(%q) status = %q, want %q (msg=%q)", tc.raw, got, tc.want, msg)
		}
		if msg == "" {
			t.Errorf("ParseClaimResponse(%q) returned empty message", tc.raw)
		}
	}
}
