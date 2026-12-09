package claudecode

import (
	"errors"
	"testing"
	"time"
)

func TestReadsAgentsMDFollowsVersionAndCaches(t *testing.T) {
	saved := claudeBinaryVersion
	t.Cleanup(func() {
		claudeBinaryVersion = saved
		readsAgentsMDCache.at = time.Time{}
	})
	calls := 0
	for _, tc := range []struct {
		version string
		err     error
		want    bool
	}{
		{"", errors.New("no claude"), false},
		{"/bin/claude 2.1.233 (Claude Code)", nil, false},
		{"/bin/claude 2.1.331 (Claude Code)", nil, true},
	} {
		claudeBinaryVersion = func() (string, error) { calls++; return tc.version, tc.err }
		readsAgentsMDCache.at = time.Time{}
		if got := ReadsAgentsMD(); got != tc.want {
			t.Fatalf("%q: got %v want %v", tc.version, got, tc.want)
		}
	}
	before := calls
	ReadsAgentsMD()
	if calls != before {
		t.Fatal("a second call within ten minutes must use the cached answer")
	}
	// After the cache expires, a failed probe keeps the last verified answer so
	// the prompt does not flip and lose the prompt cache (#4560).
	readsAgentsMDCache.at = time.Now().Add(-11 * time.Minute)
	claudeBinaryVersion = func() (string, error) { return "", errors.New("probe timed out") }
	if !ReadsAgentsMD() {
		t.Fatal("a failed probe must keep the last verified answer")
	}
}
