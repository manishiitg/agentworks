package server

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filelock"
)

var errManifestLockConflict = errors.New("project configuration is being updated; retry")

// Serialize manifest writes with a file lock alongside workflow.json.
func knowledgeManifestLock(path string) (func(), error) {
	f, err := os.OpenFile(path+".kb-lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if ok, err := filelock.TryLock(f); err != nil || !ok {
		f.Close()
		return nil, errManifestLockConflict
	}
	return func() { filelock.Unlock(f); f.Close() }, nil
}

// Ordinary manifest saves tolerate a short competing server write.
func knowledgeManifestLockWithWait(ctx context.Context, path string) (func(), error) {
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	retry := time.NewTicker(20 * time.Millisecond)
	defer retry.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, err := knowledgeManifestLock(path)
		if err == nil {
			if cancelled := ctx.Err(); cancelled != nil {
				unlock()
				return nil, cancelled
			}
			return unlock, nil
		}
		if !errors.Is(err, errManifestLockConflict) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, err
		case <-retry.C:
		}
	}
}
