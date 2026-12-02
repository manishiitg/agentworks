package step_based_workflow

import (
	"hash/fnv"
	"sync"
)

var runMetadataLocks [64]sync.Mutex

func lockRunMetadata(workspace, folder string) func() {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(workspace + "\x00" + folder))
	mu := &runMetadataLocks[hash.Sum64()%uint64(len(runMetadataLocks))]
	mu.Lock()
	return mu.Unlock
}
