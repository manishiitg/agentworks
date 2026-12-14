package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
)

// Plugin IDs are hex digests. Strip this private entry at the read boundary,
// before policy, discovery, or any caller-supplied ID can see it.
const cleanupRecord = "$pending_cleanup"

func (w skillWorkspace) savePluginIndex(idx pluginIndex, pending map[string]bool) error {
	if len(pending) > 0 {
		idx[cleanupRecord] = pluginRecord{Pending: pending}
		defer delete(idx, cleanupRecord)
	}
	data, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	return w.writePluginFile("index.json", data)
}

// Only management requests, under workspaceSkillsMu. A reinstall, rollback or
// archived release wins over a stale journal entry. Missing blobs are success.
func (w skillWorkspace) retryPluginCleanup(idx pluginIndex, pending, retained map[string]bool, changed bool) bool {
	n := len(pending)
	config, err := os.OpenRoot(w.config)
	if err != nil {
		log.Printf("[PLUGINS] event=cleanup reason=store_unavailable pending=%d", n)
		return true
	}
	defer config.Close()
	info, err := config.Lstat(".plugin-packages")
	if err != nil || !info.IsDir() {
		log.Printf("[PLUGINS] event=cleanup reason=unsafe_store pending=%d", n)
		return true
	}
	root, err := config.OpenRoot(".plugin-packages")
	if err != nil {
		return true
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		log.Printf("[PLUGINS] event=cleanup reason=store_replaced pending=%d", n)
		return true
	}
	for key, marked := range pending {
		if !marked || !pluginKey.MatchString(key) || retained[key] {
			delete(pending, key)
			continue
		}
		reason := removePluginBlob(root, key)
		if reason == "remove_failed" {
			reason = removePluginBlob(root, key)
		}
		if reason == "" {
			delete(pending, key)
		} else if changed {
			log.Printf("[PLUGINS] event=cleanup hash=%s reason=%s", key, reason)
		}
	}
	if len(pending) < n {
		if err := w.savePluginIndex(idx, pending); err != nil {
			log.Printf("[PLUGINS] event=cleanup reason=journal_write_failed count=%d", n)
			return true
		}
		log.Printf("[PLUGINS] event=cleanup settled=%d pending=%d", n-len(pending), len(pending))
	}
	return len(pending) > 0
}

// A journal key is not proof of ownership. Only remove an unchanged regular
// file in the pinned package directory, never a link or a replacement.
func removePluginBlob(root *os.Root, key string) string {
	info, err := root.Lstat(key)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil || !info.Mode().IsRegular() {
		return "not_regular_or_unreadable"
	}
	f, err := root.Open(key)
	if err != nil {
		return "unreadable"
	}
	hash := sha256.New()
	opened, statErr := f.Stat()
	if statErr != nil || !os.SameFile(info, opened) {
		f.Close()
		return "replaced"
	}
	// Bound work on an edited file. Expanded bundles are capped at 32 MiB
	// before JSON/base64 encoding.
	size, readErr := io.Copy(hash, io.LimitReader(f, 64<<20))
	f.Close()
	current, err := root.Lstat(key)
	if readErr != nil || size != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != key || err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return "changed_or_unreadable"
	}
	if err := root.Remove(key); err != nil && !os.IsNotExist(err) {
		return "remove_failed"
	}
	return ""
}
