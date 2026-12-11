package whatsapp

import (
	"go.mau.fi/whatsmeow/types"
	"testing"
)

func TestAcceptsGroup(t *testing.T) {
	for _, tc := range []struct {
		jid         string
		single, all bool
	}{
		{"1@g.us", true, true}, {"2@g.us", false, true}, {"1@s.whatsapp.net", false, false}, {"status@broadcast", false, false}, {"1@newsletter", false, false},
	} {
		jid, err := types.ParseJID(tc.jid)
		if err != nil {
			t.Fatal(err)
		}
		if acceptsGroup(jid, "1@g.us", false) != tc.single || acceptsGroup(jid, "1@g.us", true) != tc.all {
			t.Errorf("unexpected filtering for %s", tc.jid)
		}
	}
}
