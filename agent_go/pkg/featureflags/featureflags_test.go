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

// #8483: a local-stage feature is on only when run from source on a laptop; a
// server with ring test (deployment mode server) and the installed app stay off.
func TestLocalStageReachesOnlyRunFromSourceLaptops(t *testing.T) {
	saved := flags
	t.Cleanup(func() { flags = saved })
	flags = []Flag{{Name: "laptop_thing", Stage: StageLocal}}
	for _, tc := range []struct {
		ring, mode string
		want       bool
	}{
		{"test", "local", true},
		{"test", "server", false},
		{"test", "", false},
		{"", "local", false},
	} {
		t.Setenv(RingEnv, tc.ring)
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", tc.mode)
		if got := On("laptop_thing"); got != tc.want {
			t.Fatalf("ring=%q mode=%q: On=%t want %t", tc.ring, tc.mode, got, tc.want)
		}
	}
}

func TestAskThreadsHeldEvenOnSourceLaptops(t *testing.T) {
	for _, tc := range []struct{ ring, mode string }{{"test", "local"}, {"test", "server"}, {"", "local"}} {
		t.Setenv(RingEnv, tc.ring)
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", tc.mode)
		found := false
		for _, status := range Statuses() {
			if status.Name == AskThreads {
				found = true
				if status.Stage != StageLocal || status.On || On(AskThreads) {
					t.Fatal("Ask rollout must stay held until integration is complete")
				}
			}
		}
		if !found {
			t.Fatal("missing Ask flag")
		}
	}
}
