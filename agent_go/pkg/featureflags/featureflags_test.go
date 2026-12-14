package featureflags

import "testing"

// #8043: a feature at stage test reaches test installations only; a missing or
// unknown ring is a customer, so an unset server never shows unfinished work.
func TestFlagsReachTestInstallationsFirstThenEveryone(t *testing.T) {
	saved := flags
	t.Cleanup(func() { flags = saved })
	flags = []Flag{{Name: "new_thing", Stage: StageTest}, {Name: "settled_thing", Stage: StageEveryone}}

	for _, tc := range []struct {
		ring              string
		wantRing          string
		newThing, settled bool
	}{
		{"", RingCustomer, false, true},
		{"customer", RingCustomer, false, true},
		{"staging", RingCustomer, false, true},
		{"test", RingTest, true, true},
		{" TEST ", RingTest, true, true},
	} {
		t.Setenv(RingEnv, tc.ring)
		if Ring() != tc.wantRing || On("new_thing") != tc.newThing || On("settled_thing") != tc.settled || On("unknown") {
			t.Fatalf("ring %q: Ring=%s new=%t settled=%t unknown=%t", tc.ring, Ring(), On("new_thing"), On("settled_thing"), On("unknown"))
		}
	}
	if got := Statuses(); len(got) != 2 || got[0].Name != "new_thing" || !got[0].On {
		t.Fatalf("statuses on a test install = %+v", got)
	}
}
