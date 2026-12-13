package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type appReceipt struct {
	IDs      map[string]string
	Revision string
	file     string
}

func openAppReceipt(key string) (*appReceipt, error) {
	root, e := publicationStateRoot()
	if e != nil {
		return nil, e
	}
	file := filepath.Join(root, "apps", fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
	r := &appReceipt{file: file, IDs: map[string]string{}}
	raw, e := os.ReadFile(file)
	if os.IsNotExist(e) {
		return r, nil
	}
	if e != nil || json.Unmarshal(raw, r) != nil || r.IDs == nil {
		return nil, fmt.Errorf("Could not load publication history")
	}
	return r, nil
}
func (r *appReceipt) save() error { return fsutil.WriteJSONAtomic(r.file, r, 0600) }

var appAssetPath = regexp.MustCompile(`\bdb/assets/(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_-][A-Za-z0-9._-]*\.(?:png|jpg|jpeg|webp|svg|gif|mp3|mp4|webm|woff2?|csv|json|pdf)\b`)

func appAssets(files map[string]string) []string {
	var paths []string
	for _, text := range files {
		for _, name := range appAssetPath.FindAllString(text, -1) {
			if !appSelected(paths, name) {
				paths = append(paths, name)
			}
		}
	}
	sort.Strings(paths)
	return paths
}
func replaceAppReferences(files map[string]string, ids map[string]string) {
	for src, dest := range ids {
		if strings.HasPrefix(src, "function:") || src == "" || dest == "" {
			continue
		}
		for name, text := range files {
			if strings.Contains(text, src) {
				files[name] = strings.ReplaceAll(text, src, dest)
			}
		}
	}
}

func workflowReceiptKey(target, team, source, workflow string) string {
	return "release:" + target + ":" + appReleaseID(team, source, "workflow:"+workflow)
}

func unsharedWorkflows(ids []string, online map[string]string) []string {
	var pending []string
	for _, id := range ids {
		if online[id] == "" && !appSelected(pending, id) {
			pending = append(pending, id)
		}
	}
	return pending
}
