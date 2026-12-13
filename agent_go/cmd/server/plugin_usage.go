package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// Only evidence of a successful installed guide read. Neither discovery,
// selection, installation, model claims nor a projection counts as usage.
type catalogReads struct {
	ProjectHash string             `json:"project_hash"`
	Refs        []catalogPluginRef `json:"refs"`
}

var catalogReadLocks [64]sync.Mutex

func catalogReadPath(owner, session string) (string, *sync.Mutex, error) {
	if owner == "" || session == "" {
		return "", nil, errors.New("missing owner or session")
	}
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", nil, err
	}
	key := sha256.Sum256([]byte(owner + "\x00" + session))
	return filepath.Join(root, "plugin-reads", fmt.Sprintf("%x.json", key)), &catalogReadLocks[int(key[0])%len(catalogReadLocks)], nil
}
func loadCatalogReads(path, project string) (catalogReads, error) {
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(project)))
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return catalogReads{expected, []catalogPluginRef{}}, nil
	}
	var state catalogReads
	if err != nil || json.Unmarshal(raw, &state) != nil || state.ProjectHash != expected || len(state.Refs) > 512 {
		return catalogReads{}, errors.New("plugin usage unavailable")
	}
	return state, nil
}

// The marker is workspace input, not proof. Resolve it as the owner and
// compare the actual returned body and description to the published guide.
// Local devices do not transmit usage to a server.
func recordCatalogRead(owner, project, session, name string, file skills.InstalledSkillFile) {
	if IsLocalMode() || !isOwnerOriginatedTurn(session, owner) || !crewProjectOwnedByCallerStrict(owner, project) {
		return
	}
	var ref catalogPluginRef
	guidePath := companyskills.SkillFile
	if strings.HasPrefix(file.CatalogSource, catalogBundlePrefix) {
		name = strings.TrimPrefix(file.CatalogSource, catalogBundlePrefix)
		if name == "" || companyskills.NormalizeSlug(name) != name || file.CatalogVersion == "" || file.CatalogGuide == "" || companyskills.NormalizeSlug(file.CatalogGuide) != file.CatalogGuide {
			return
		}
		ref = catalogPluginRef{file.CatalogSource, file.CatalogVersion}
		guidePath = "skills/" + file.CatalogGuide + "/SKILL.md"
	} else {
		var marker companySkillRecord
		if json.Unmarshal([]byte(file.CatalogMarker), &marker) != nil || marker.resolvedSlug() != name || companyskills.NormalizeSlug(name) != name || name == "" || marker.Version == "" {
			return
		}
		ref = catalogPluginRef{companySkillSourcePrefix + name, marker.Version}
	}
	path, mu, err := catalogReadPath(owner, session)
	if err != nil {
		return
	}

	mu.Lock()
	state, err := loadCatalogReads(path, project)
	mu.Unlock()
	if err != nil || len(state.Refs) >= 512 || slices.Contains(state.Refs, ref) {
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		return
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: owner})
	pkg, err := store.GetFor(companySkillActor(ctx, false), name)
	if err != nil || pkg.Version != ref.Digest {
		return
	}
	files, err := decodeCompanySkillPackageFiles(pkg)
	if err != nil {
		return
	}
	if (len(pkg.PluginGuides) > 0) != (guidePath != companyskills.SkillFile) {
		return
	}
	sk, err := skills.ParseSkillFromContent(string(files[guidePath]), name, guidePath)
	if err != nil || sk.Content != file.Content || sk.Frontmatter.Description != file.Description {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	state, err = loadCatalogReads(path, project)
	if err != nil || !isOwnerOriginatedTurn(session, owner) || len(state.Refs) >= 512 || slices.Contains(state.Refs, ref) {
		return
	}
	state.Refs = append(state.Refs, ref)
	if os.MkdirAll(filepath.Dir(path), 0700) != nil || fsutil.WriteJSONAtomic(path, state, 0600) != nil {
		log.Printf("[PLUGINS] event=usage_refused session=%s reason=private_storage_failed", session)
		return
	}
	log.Printf("[PLUGINS] event=usage_confirmed session=%s source=installed_guide", session)
}

// Call only after admitting the fork. Source keys come from the server's
// source conversation record, not a recipient-supplied reference list.
func confirmedCatalogReads(owner, project, session string, noteOnly bool) []catalogPluginRef {
	none := []catalogPluginRef{}
	if noteOnly || project == "" {
		return none
	}
	path, mu, err := catalogReadPath(owner, session)
	if err != nil {
		return none
	}
	mu.Lock()
	defer mu.Unlock()
	state, err := loadCatalogReads(path, project)
	if err != nil || state.Refs == nil {
		return none
	}
	return state.Refs
}
func deleteCatalogReads(owner, session string) error {
	path, mu, err := catalogReadPath(owner, session)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
