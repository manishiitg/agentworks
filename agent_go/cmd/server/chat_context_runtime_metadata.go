package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
)

const (
	chatContextRuntimeNegativeTTL = 5 * time.Second
	chatContextRuntimeRemoteTTL   = 5 * time.Second
	chatContextRuntimeCacheMax    = 1024
)

type chatContextRuntimeCacheEntry struct {
	sessionID string
	found     bool
	fsPath    string
	modTime   time.Time
	size      int64
	checkedAt time.Time
	runtime   *ChatHistoryAgentRuntime
}

var (
	chatContextRuntimeCacheMu      sync.RWMutex
	chatContextRuntimeCache        = map[string]chatContextRuntimeCacheEntry{}
	chatContextRuntimeCacheLookups atomic.Int64
)

func invalidateChatContextRuntimeMetadataCache(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	chatContextRuntimeCacheMu.Lock()
	for k, entry := range chatContextRuntimeCache {
		if entry.sessionID == sessionID {
			delete(chatContextRuntimeCache, k)
		}
	}
	chatContextRuntimeCacheMu.Unlock()
}

func cloneChatContextRuntime(rt *ChatHistoryAgentRuntime) *ChatHistoryAgentRuntime {
	if rt == nil {
		return nil
	}
	cp := *rt
	return &cp
}

func cachedChatContextRuntimeMetadata(cacheKey string, now time.Time) (*ChatHistoryAgentRuntime, bool) {
	chatContextRuntimeCacheMu.RLock()
	entry, ok := chatContextRuntimeCache[cacheKey]
	chatContextRuntimeCacheMu.RUnlock()
	if !ok {
		return nil, false
	}
	if !entry.found {
		if now.Sub(entry.checkedAt) < chatContextRuntimeNegativeTTL {
			return nil, true
		}
		return nil, false
	}
	if entry.fsPath != "" {
		info, err := os.Stat(entry.fsPath)
		if err == nil && info.ModTime().Equal(entry.modTime) && info.Size() == entry.size {
			return cloneChatContextRuntime(entry.runtime), true
		}
		return nil, false
	}
	if now.Sub(entry.checkedAt) < chatContextRuntimeRemoteTTL {
		return cloneChatContextRuntime(entry.runtime), true
	}
	return nil, false
}

func storeChatContextRuntimeMetadataCache(cacheKey string, entry chatContextRuntimeCacheEntry) {
	chatContextRuntimeCacheMu.Lock()
	if len(chatContextRuntimeCache) >= chatContextRuntimeCacheMax {
		clear(chatContextRuntimeCache)
	}
	chatContextRuntimeCache[cacheKey] = entry
	chatContextRuntimeCacheMu.Unlock()
}

// Only called after the context route resolved this person's own saved tab.
// Do not use the turn's resume resolver here: that loads every message just to
// display the provider/model/native handle in the composer's context controls.
func chatContextRuntimeMetadata(owner string, record ProductConversationRecord) *ChatHistoryAgentRuntime {
	workspace := productConversationRuntimeWorkspace(owner, normalizeConversationWorkspace(record.WorkspacePath))
	// Match the existing history gate before any header read or cache lookup. A Run person's
	// settings must not expose the owner's private Builder runtime metadata.
	if crewBuilderDiskHiddenFromUser(owner, workspace) {
		return nil
	}
	cacheKey := owner + "\x00" + workspace + "\x00" + record.SessionID
	now := time.Now()
	if cached, hit := cachedChatContextRuntimeMetadata(cacheKey, now); hit {
		return cached
	}
	chatContextRuntimeCacheLookups.Add(1)
	started := time.Now()
	found := false
	defer func() {
		log.Printf("[CHAT_CONTEXT_RUNTIME] session=%s elapsed_ms=%d found=%t", record.SessionID, time.Since(started).Milliseconds(), found)
	}()
	path, ok, err := FindChatHistoryConversationPathForSession(owner, record.SessionID, workspace)
	if err != nil || !ok {
		if err == nil {
			storeChatContextRuntimeMetadataCache(cacheKey, chatContextRuntimeCacheEntry{
				sessionID: record.SessionID,
				found:     false,
				checkedAt: time.Now(),
			})
		}
		return nil
	}
	fsPath := resolvedChatHistoryPath(chatHistoryStoragePath(path))
	localRead := true
	data, err := chatlog.RuntimeMetadata(fsPath)
	if os.IsNotExist(err) {
		localRead = false
		content, exists, readErr := readFileFromWorkspaceQuery(context.Background(), chatHistoryStoragePath(path), "runtime_metadata=true")
		if readErr != nil || !exists {
			if readErr == nil {
				storeChatContextRuntimeMetadataCache(cacheKey, chatContextRuntimeCacheEntry{
					sessionID: record.SessionID,
					found:     false,
					checkedAt: time.Now(),
				})
			}
			return nil
		}
		data, err = []byte(content), nil
	}
	if err != nil {
		return nil
	}
	var metadata struct {
		Runtime *ChatHistoryAgentRuntime `json:"runtime"`
		Mode    string                   `json:"workshop_mode"`
	}
	if json.Unmarshal(data, &metadata) != nil || metadata.Runtime == nil {
		return nil
	}
	if metadata.Runtime.WorkshopMode == "" {
		metadata.Runtime.WorkshopMode = normalizeChatHistoryWorkshopMode(metadata.Mode)
	}
	normalizeChatHistoryRuntime(metadata.Runtime)
	found = true
	entry := chatContextRuntimeCacheEntry{
		sessionID: record.SessionID,
		found:     true,
		checkedAt: time.Now(),
		runtime:   cloneChatContextRuntime(metadata.Runtime),
	}
	if localRead {
		if info, statErr := os.Stat(fsPath); statErr == nil {
			entry.fsPath = fsPath
			entry.modTime = info.ModTime()
			entry.size = info.Size()
		}
	}
	storeChatContextRuntimeMetadataCache(cacheKey, entry)
	return metadata.Runtime
}
