package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// "All my computers" for skills (#7107). A person's own skill is kept on their home server (homeVaultServer), in a
// store of their own that only they and the server's administrators can reach: it is not a Company skill. A project
// that has the skill keeps its files, marked with whose skill they are, and follows the saved one: an edit made on a
// Mac is saved for all the person's computers, and a newer one is fetched into a project that did not edit its copy.

// --- Where the skills are kept -----------------------------------------------------------------------------------

var (
	mySkillStoresMu sync.Mutex
	mySkillStores   = map[string]*companyskills.Store{}
)

// mySkillsStore is person's own skills on this server; nil when they have none yet and create is false.
func mySkillsStore(person string, create bool) (*companyskills.Store, error) {
	base, err := workflowCLIStateRoot()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(base, "my-skills", sanitizeUserIDForPath(person))
	mySkillStoresMu.Lock()
	defer mySkillStoresMu.Unlock()
	if st := mySkillStores[root]; st != nil {
		return st, nil
	}
	if _, err := os.Stat(root); err != nil && !create {
		return nil, nil
	}
	st, err := companyskills.New(root)
	if err == nil {
		mySkillStores[root] = st
	}
	return st, err
}

// mySkillOwner is the person acting in their own store, where every rule about other people's skills is moot.
func mySkillOwner(person string) companyskills.Actor {
	return companyskills.Actor{UserID: person, IsAdmin: true}
}

// mySkillTag marks an installed copy as person's skill. Projects are shared, so the file names nobody.
func mySkillTag(person string) string {
	sum := sha256.Sum256([]byte("my-skill:" + person))
	return hex.EncodeToString(sum[:])[:12]
}

func mySkillError(code, message string) error {
	return &companyskills.Error{Code: code, Message: message}
}

// mySkillErrorLine is an error in words for the person: the store they share with Company skills speaks of those.
func mySkillErrorLine(err error) string {
	var ce *companyskills.Error
	line := err.Error()
	if errors.As(err, &ce) {
		line = ce.Message
	}
	return strings.NewReplacer("Company skill", "Skill", "company skill", "skill", "a skills", "skills").Replace(line)
}

func mySkillErrorCode(err error) string {
	var ce *companyskills.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return "INTERNAL_ERROR"
}

// saveMySkill stores one skill. base is the version the change was made from: a different saved one is not replaced
// unless replace says so.
func saveMySkill(person, slug string, files []companyskills.SkillFileInput, base string, replace bool) (*companyskills.SkillSummary, error) {
	person = mySkillHolder(person, slug)
	st, err := mySkillsStore(person, true)
	if err != nil {
		return nil, err
	}
	version, err := companyskills.PackageVersion(files)
	if err != nil {
		return nil, err
	}
	if cur, err := st.GetFor(mySkillOwner(person), slug); err == nil && cur.Version != version && cur.Version != base && !replace {
		return nil, mySkillError("EXISTS", "You already have a different "+slug+" skill on all your computers.")
	}
	return st.PublishWithOptions(mySkillOwner(person), slug, files, companyskills.PublishOptions{Access: companyskills.AccessUsers})
}

// --- The server side: the person's Mac calls these ---------------------------------------------------------------

// mySkillsChange admits a change from the person's own Mac; a web page cannot put instructions on their computers.
func mySkillsChange(w http.ResponseWriter, r *http.Request) (string, bool) {
	person, ok := vaultMeCaller(w, r)
	if ok && (r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "") {
		log.Printf("[MY_SKILLS] event=change_refused user=%s reason=web_page", person)
		writeUsersError(w, http.StatusForbidden, "Skills are moved here from your Mac.")
		return "", false
	}
	return person, ok
}

func writeMySkillError(w http.ResponseWriter, person, slug string, err error) {
	log.Printf("[MY_SKILLS] event=refused user=%s skill=%s reason=%s err=%v", person, slug, mySkillErrorCode(err), err)
	if mySkillErrorCode(err) == "EXISTS" {
		externalError(w, http.StatusConflict, "EXISTS", mySkillErrorLine(err))
		return
	}
	writeCompanySkillsError(w, err)
}

// GET /api/my-skills
func (api *StreamingAPI) handleMySkills(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	list, err := mySkillsHere(person)
	if err != nil {
		writeMySkillError(w, person, "", err)
		return
	}
	logOnChange("my_skills|"+person, "[MY_SKILLS] event=list user=%s skills=%d", person, len(list))
	externalJSON(w, map[string]any{"skills": list})
}

// GET /api/my-skills/{slug}
func (api *StreamingAPI) handleMySkillGet(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	slug := mux.Vars(r)["slug"]
	pkg, err := mySkillHere(person, slug)
	if err != nil {
		writeMySkillError(w, person, slug, err)
		return
	}
	externalJSON(w, pkg)
}

type mySkillChange struct {
	Files   []companyskills.SkillFileInput `json:"files"`
	Base    string                         `json:"base,omitempty"`
	Replace bool                           `json:"replace,omitempty"`
}

// PUT /api/my-skills/{slug}
func (api *StreamingAPI) handleMySkillSave(w http.ResponseWriter, r *http.Request) {
	person, ok := mySkillsChange(w, r)
	if !ok {
		return
	}
	slug := mux.Vars(r)["slug"]
	var in mySkillChange
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&in) != nil {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Send the skill's files.")
		return
	}
	saved, err := saveMySkill(person, slug, in.Files, in.Base, in.Replace)
	if err != nil {
		writeMySkillError(w, person, slug, err)
		return
	}
	markVaultHome(person)
	log.Printf("[MY_SKILLS] event=saved user=%s skill=%s version=%s files=%d", person, saved.Slug, saved.Version, saved.FileCount)
	externalJSON(w, saved)
}

// DELETE /api/my-skills/{slug}
func (api *StreamingAPI) handleMySkillRemove(w http.ResponseWriter, r *http.Request) {
	person, ok := mySkillsChange(w, r)
	if !ok {
		return
	}
	slug := mux.Vars(r)["slug"]
	if err := removeMySkillHere(person, slug); err != nil {
		writeMySkillError(w, person, slug, err)
		return
	}
	log.Printf("[MY_SKILLS] event=removed user=%s skill=%s", person, slug)
	externalJSON(w, map[string]any{"slug": slug})
}

// mySkillsHere are the skills of the person and of their linked accounts; on a name clash the person's own one.
func mySkillsHere(person string) ([]companyskills.SkillSummary, error) {
	out := []companyskills.SkillSummary{}
	have := map[string]bool{}
	for _, account := range ownAccounts(person) {
		st, err := mySkillsStore(account, false)
		if err != nil {
			return nil, err
		}
		if st == nil {
			continue
		}
		list, err := st.ListFor(mySkillOwner(account), "")
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			if !have[s.Slug] {
				have[s.Slug] = true
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// mySkillHolder is which of the person's accounts has the skill; the person when none does.
func mySkillHolder(person, slug string) string {
	accounts := ownAccounts(person)
	if len(accounts) == 1 {
		return person
	}
	for _, account := range accounts {
		if st, err := mySkillsStore(account, false); err == nil && st != nil {
			if _, err := st.GetFor(mySkillOwner(account), slug); err == nil {
				return account
			}
		}
	}
	return person
}

func mySkillHere(person, slug string) (*companyskills.SkillPackage, error) {
	person = mySkillHolder(person, slug)
	st, err := mySkillsStore(person, false)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, mySkillError("NOT_FOUND", "Skill not found.")
	}
	return st.GetFor(mySkillOwner(person), slug)
}

func removeMySkillHere(person, slug string) error {
	person = mySkillHolder(person, slug)
	st, err := mySkillsStore(person, false)
	if err != nil || st == nil {
		return err
	}
	if err := st.DeleteFor(mySkillOwner(person), slug); err != nil && mySkillErrorCode(err) != "NOT_FOUND" {
		return err
	}
	return nil
}

// --- Reaching them from any computer -----------------------------------------------------------------------------

type mySkillsEntry struct {
	at   time.Time
	list []companyskills.SkillSummary
	ok   bool
}

var (
	mySkillsCache      sync.Map // person|connection -> mySkillsEntry
	mySkillsRefreshing sync.Map
	mySkillsSyncedAt   sync.Map // person|workspace -> time.Time
)

func forgetMySkills(person string) {
	mySkillsCache.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, person+"|") {
			mySkillsCache.Delete(k)
		}
		return true
	})
}

func mySkillsRequest(ctx context.Context, person string, conn desktopConnection, method, slug string, payload any, timeout time.Duration, out any) error {
	route := "/api/my-skills"
	if slug != "" {
		route += "/" + url.PathEscape(slug)
	}
	server := firstNonEmptyTrimmed(conn.Name, "your company's server")
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, method, route, payload, timeout)
	if err != nil {
		return mySkillError("BUSY", server+" can't be reached right now; try again when this computer is online.")
	}
	if status == http.StatusOK {
		if out != nil && json.Unmarshal(body, out) != nil {
			return mySkillError("BUSY", server+" sent an answer that can't be read; try again.")
		}
		return nil
	}
	var coded struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if json.Unmarshal(body, &coded) == nil && coded.Error.Message != "" {
		return mySkillError(coded.Error.Code, coded.Error.Message)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return mySkillError("UNAUTHENTICATED", "Sign in to "+server+" again from Settings, then try again.")
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return mySkillError("UNAVAILABLE", server+" can't keep skills for all your computers yet; it needs an update.")
	}
	return mySkillError("BUSY", fmt.Sprintf("%s couldn't do that (HTTP %d); try again.", server, status))
}

func fetchMySkills(ctx context.Context, person string, conn desktopConnection) mySkillsEntry {
	var out struct {
		Skills []companyskills.SkillSummary `json:"skills"`
	}
	err := mySkillsRequest(ctx, person, conn, http.MethodGet, "", nil, 3*time.Second, &out)
	reason := ""
	if err != nil {
		reason = mySkillErrorCode(err)
	}
	logOnChange("my_skills_remote|"+person+"|"+conn.ID, "[MY_SKILLS] event=remote_list user=%s conn=%s ok=%t skills=%d reason=%s", person, serverVaultConnShort(conn.ID), err == nil, len(out.Skills), reason)
	entry := mySkillsEntry{at: time.Now(), list: out.Skills, ok: err == nil}
	mySkillsCache.Store(person+"|"+conn.ID, entry)
	return entry
}

// mySkillsList is person's skills on all their computers: remembered for a minute, then refreshed in the background.
// false means they cannot be known right now (no server, or it did not answer).
func mySkillsList(ctx context.Context, person string) ([]companyskills.SkillSummary, bool) {
	if person == "" {
		return nil, false
	}
	if !IsLocalMode() {
		list, err := mySkillsHere(person)
		return list, err == nil
	}
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return nil, false
	}
	key := person + "|" + home.ID
	if cached, ok := mySkillsCache.Load(key); ok {
		entry := cached.(mySkillsEntry)
		age := time.Since(entry.at)
		if age < macOwnVaultFresh {
			return entry.list, entry.ok
		}
		if age < macOwnVaultStale {
			if _, busy := mySkillsRefreshing.LoadOrStore(key, struct{}{}); !busy {
				go func() {
					defer mySkillsRefreshing.Delete(key)
					if next := fetchMySkills(context.Background(), person, home); !next.ok && entry.ok {
						mySkillsCache.Store(key, entry)
					}
				}()
			}
			return entry.list, entry.ok
		}
	}
	entry := fetchMySkills(ctx, person, home)
	return entry.list, entry.ok
}

func mySkillGet(ctx context.Context, person, slug string) (*companyskills.SkillPackage, error) {
	if !IsLocalMode() {
		return mySkillHere(person, slug)
	}
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return nil, mySkillNoServer()
	}
	var pkg companyskills.SkillPackage
	if err := mySkillsRequest(ctx, person, home, http.MethodGet, slug, nil, remoteCompanySkillsPkgTimeout, &pkg); err != nil {
		return nil, err
	}
	return &pkg, nil
}

func mySkillSave(ctx context.Context, person, slug string, change mySkillChange) (*companyskills.SkillSummary, error) {
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return nil, mySkillNoServer()
	}
	var saved companyskills.SkillSummary
	if err := mySkillsRequest(ctx, person, home, http.MethodPut, slug, change, remoteCompanySkillsPkgTimeout, &saved); err != nil {
		return nil, err
	}
	forgetMySkills(person)
	return &saved, nil
}

func mySkillRemove(ctx context.Context, person, slug string) error {
	if !IsLocalMode() {
		return removeMySkillHere(person, slug)
	}
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return mySkillNoServer()
	}
	err := mySkillsRequest(ctx, person, home, http.MethodDelete, slug, nil, remoteCompanySkillsTimeout, nil)
	forgetMySkills(person)
	return err
}

func mySkillNoServer() error {
	return mySkillError("UNAVAILABLE", "Sign in to your company's server in Settings first. Your skills reach your other computers through it.")
}

// --- The copies in a project -------------------------------------------------------------------------------------

// installedMySkill is the saved skill an installed copy belongs to, with the copy's record; false for any other skill.
func installedMySkill(sk skills.Skill, mine []companyskills.SkillSummary) (companyskills.SkillSummary, companySkillRecord, bool) {
	var rec companySkillRecord
	if sk.BrainSource == "" || json.Unmarshal([]byte(sk.BrainSource), &rec) != nil || rec.Mine == "" {
		return companyskills.SkillSummary{}, rec, false
	}
	for _, s := range mine {
		if s.Slug == rec.Slug && mySkillTag(s.PublishedBy) == rec.Mine {
			return s, rec, true
		}
	}
	return companyskills.SkillSummary{}, rec, false
}

func markMySkill(ctx context.Context, workspaceAPIURL, workspace, folder string, s companyskills.SkillSummary) error {
	return skills.SetSkillSourceIn(ctx, workspaceAPIURL, workspace, folder, map[string]any{"slug": s.Slug, "version": s.Version, "mine": mySkillTag(s.PublishedBy)})
}

func mySkillFiles(ctx context.Context, workspaceAPIURL, workspace, folder string) ([]companyskills.SkillFileInput, error) {
	raw, err := skills.SkillPackageIn(ctx, workspaceAPIURL, workspace, folder)
	if err != nil {
		return nil, err
	}
	files := []companyskills.SkillFileInput{}
	for rel, data := range raw {
		// A skill is kept without hidden files and what a program left behind.
		if strings.HasPrefix(rel, ".") || strings.Contains(rel, "/.") || strings.Contains("/"+rel, "/__pycache__/") {
			continue
		}
		f := companyskills.SkillFileInput{Path: rel}
		if utf8.Valid(data) {
			f.Content = string(data)
		} else {
			f.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		}
		files = append(files, f)
	}
	return files, nil
}

// installMySkill writes the saved skill over the copy in folder.
func installMySkill(ctx context.Context, workspaceAPIURL, workspace, folder string, pkg *companyskills.SkillPackage) error {
	files, err := decodeCompanySkillPackageFiles(pkg)
	if err != nil {
		return err
	}
	if err := skills.InstallSkillFilesIn(workspaceAPIURL, workspace, folder, files); err != nil {
		return err
	}
	return markMySkill(ctx, workspaceAPIURL, workspace, folder, pkg.SkillSummary)
}

// syncMySkills brings a project's copies of person's skills and the saved ones together.
func syncMySkills(ctx context.Context, person, workspaceAPIURL, workspace string, inv *skills.WorkspaceInventory) {
	if inv == nil || workspace == "" {
		return
	}
	var mine []companyskills.SkillSummary
	for i := range inv.Skills {
		sk := &inv.Skills[i]
		if !strings.Contains(sk.BrainSource, `"mine"`) {
			continue
		}
		if mine == nil {
			list, ok := mySkillsList(ctx, person)
			if !ok || len(list) == 0 {
				return
			}
			mine = list
		}
		latest, rec, ok := installedMySkill(*sk, mine)
		if !ok {
			continue
		}
		event, err := syncMySkill(ctx, person, workspaceAPIURL, workspace, sk, latest, rec)
		if event != "" {
			logOnChange("my_skill_sync|"+person+"|"+workspace+"|"+sk.FolderName, "[MY_SKILLS] event=%s user=%s workspace=%s skill=%s from=%s to=%s err=%v", event, person, workspace, sk.FolderName, shortSkillVersion(rec.Version), shortSkillVersion(latest.Version), err)
		}
	}
}

func syncMySkill(ctx context.Context, person, workspaceAPIURL, workspace string, sk *skills.Skill, latest companyskills.SkillSummary, rec companySkillRecord) (string, error) {
	if !sk.BrainEdited {
		if latest.Version == rec.Version {
			return "", nil
		}
		pkg, err := mySkillGet(ctx, person, latest.Slug)
		if err == nil {
			err = installMySkill(ctx, workspaceAPIURL, workspace, sk.FolderName, pkg)
		}
		if err != nil {
			return "fetch_failed", err
		}
		for _, f := range pkg.Files {
			if f.Path == companyskills.SkillFile {
				if parsed, err := skills.ParseSkillFromContent(f.Content, sk.FolderName, sk.FilePath); err == nil {
					sk.Frontmatter, sk.Content, sk.ValidationError = parsed.Frontmatter, parsed.Content, ""
				}
			}
		}
		invalidateWorkspaceCompanySkillSync(workspace)
		return "fetched", nil
	}
	if !IsLocalMode() {
		// In a project online other people edit the files too; only the person's own Mac changes their saved skill.
		return "", nil
	}
	files, err := mySkillFiles(ctx, workspaceAPIURL, workspace, sk.FolderName)
	if err != nil {
		return "save_failed", err
	}
	version, err := companyskills.PackageVersion(files)
	if err != nil {
		return "save_failed", err
	}
	if version != latest.Version {
		if latest.Version != rec.Version {
			return "both_changed", nil // the project keeps its copy; the row's menu saves it over the other
		}
		saved, err := mySkillSave(ctx, person, latest.Slug, mySkillChange{Files: files, Base: rec.Version})
		if err != nil {
			return "save_failed", err
		}
		latest = *saved
	}
	if err := markMySkill(ctx, workspaceAPIURL, workspace, sk.FolderName, latest); err != nil {
		return "save_failed", err
	}
	sk.BrainEdited = false
	return "saved_edit", nil
}

// syncMySkillsSoon is syncMySkills for a chat's turn: in the background, at most every few minutes per project.
func syncMySkillsSoon(person, workspaceAPIURL, workspace string) {
	if person == "" || workspace == "" {
		return
	}
	key := person + "|" + workspace
	if at, ok := mySkillsSyncedAt.Load(key); ok && time.Since(at.(time.Time)) < 3*time.Minute {
		return
	}
	mySkillsSyncedAt.Store(key, time.Now())
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if list, ok := mySkillsList(ctx, person); !ok || len(list) == 0 {
			return
		}
		if inv, err := skills.DiscoverSkillsIn(workspaceAPIURL, workspace); err == nil {
			syncMySkills(ctx, person, workspaceAPIURL, workspace, inv)
		}
	}()
}

// placeMySkills says, for a project's skill list, which skills are on all the person's computers and which can be
// moved there, and returns the person's skills this project does not have yet.
func placeMySkills(ctx context.Context, person, workspace string, inv *skills.WorkspaceInventory) []skills.MySkill {
	mine, ok := mySkillsList(ctx, person)
	here := map[string]bool{}
	for i := range inv.Skills {
		sk := &inv.Skills[i]
		here[sk.FolderName] = true
		latest, rec, own := installedMySkill(*sk, mine)
		if own {
			here[latest.Slug] = true
			sk.Everywhere = true
		}
		// A Company skill reaches every computer from Company already.
		fromCompany := sk.BrainSource != "" && rec.Mine == ""
		sk.CanMove = ok && IsLocalMode() && (own || !fromCompany && sk.ValidationError == "" && sk.IsCustomWorkspaceSkill(workspace))
	}
	out := []skills.MySkill{}
	for _, s := range mine {
		if !here[s.Slug] {
			out = append(out, skills.MySkill{Slug: s.Slug, Name: s.Name, Description: s.Description})
		}
	}
	return out
}

// setSkillPlace moves one of the person's skills: "all" (all their computers), "mac" (this Mac only), "add" (a skill
// on all their computers into this project), "remove" (off all their computers).
func setSkillPlace(ctx context.Context, person, workspace, name, place string, replace bool) (vaultPlaceOutcome, error) {
	ws := getWorkspaceAPIURL()
	refuse := func(reason, line string) (vaultPlaceOutcome, error) {
		log.Printf("[MY_SKILLS] event=move_refused user=%s workspace=%s skill=%s place=%s reason=%s", person, workspace, name, place, reason)
		return vaultPlaceOutcome{}, errors.New(line)
	}
	fail := func(err error) (vaultPlaceOutcome, error) {
		return refuse(strings.ToLower(mySkillErrorCode(err)), mySkillErrorLine(err))
	}
	done := func(line string) (vaultPlaceOutcome, error) {
		forgetMySkills(person)
		log.Printf("[MY_SKILLS] event=moved user=%s workspace=%s skill=%s place=%s", person, workspace, name, place)
		return vaultPlaceOutcome{Moved: true, Message: line}, nil
	}
	if person == "" {
		return refuse("no_person", "Sign in to move your skills.")
	}
	if (place == "all" || place == "mac") && !IsLocalMode() {
		return refuse("not_mac", "Choose this in the AgentWorks app on your Mac.")
	}
	if !personVaultActive(person) {
		return refuse("no_own_account", "Your account can't keep its own skills.")
	}
	inv, err := skills.DiscoverSkillsIn(ws, workspace)
	if err != nil {
		return fail(err)
	}
	var sk *skills.Skill
	for i := range inv.Skills {
		if inv.Skills[i].FolderName == name {
			sk = &inv.Skills[i]
		}
	}
	forgetMySkills(person)
	mine, ok := mySkillsList(ctx, person)
	if !ok {
		if IsLocalMode() {
			home, signedIn := homeVaultServer(ctx, person)
			if !signedIn {
				return fail(mySkillNoServer())
			}
			// The list says only yes or no: ask once more for the reason.
			if err := mySkillsRequest(ctx, person, home, http.MethodGet, "", nil, remoteCompanySkillsTimeout, nil); err != nil {
				return fail(err)
			}
		}
		return fail(mySkillError("BUSY", "Your skills can't be read right now; try again."))
	}
	find := func() (companyskills.SkillSummary, bool) {
		if sk != nil {
			if s, _, own := installedMySkill(*sk, mine); own {
				return s, true
			}
		}
		for _, s := range mine {
			if s.Slug == companyskills.NormalizeSlug(name) && (sk == nil || place == "remove") {
				return s, true
			}
		}
		return companyskills.SkillSummary{}, false
	}
	saved, isMine := find()
	switch place {
	case "all":
		switch {
		case sk == nil:
			return refuse("no_such_skill", "This project has no skill called "+name+".")
		case sk.SourceType == "plugin" || sk.Managed || sk.Builtin || sk.FilePath == "":
			return refuse("platform_skill", name+" comes with AgentWorks, so every computer has it already.")
		}
		slug, base := companyskills.NormalizeSlug(name), ""
		if isMine {
			slug = saved.Slug
		} else if _, rec, _ := installedMySkill(*sk, mine); sk.BrainSource != "" && rec.Mine == "" {
			return refuse("company_skill", name+" is a Company skill. On your other computer, add it from Skills › Company.")
		}
		files, err := mySkillFiles(ctx, ws, workspace, name)
		if err != nil {
			return fail(err)
		}
		out, err := mySkillSave(ctx, person, slug, mySkillChange{Files: files, Base: base, Replace: replace})
		if err != nil && mySkillErrorCode(err) == "EXISTS" {
			log.Printf("[MY_SKILLS] event=move_refused user=%s workspace=%s skill=%s place=%s reason=different_skill_exists", person, workspace, name, place)
			return vaultPlaceOutcome{NeedsReplace: true, Message: "You already have a different " + slug + " skill on all your computers. Replace it with this one?"}, nil
		}
		if err != nil {
			return fail(err)
		}
		if err := markMySkill(ctx, ws, workspace, name, *out); err != nil {
			return refuse("not_marked", name+" is on all your computers, but this project's copy couldn't be linked to it; try again.")
		}
		return done(name + " is on all your computers now. Add it to a project there from Skills.")
	case "mac":
		if sk == nil || !isMine {
			return vaultPlaceOutcome{Moved: true, Message: name + " is already on this Mac only."}, nil
		}
		if err := mySkillRemove(ctx, person, saved.Slug); err != nil {
			return fail(err)
		}
		if err := skills.SetSkillSourceIn(ctx, ws, workspace, name, nil); err != nil {
			return refuse("not_unmarked", name+" is off your other computers, but this project's copy couldn't be updated; try again.")
		}
		return done(name + " is on this Mac only now. Projects on your other computers that use it keep their copy.")
	case "add":
		switch {
		case !isMine && sk != nil:
			return refuse("name_taken", "This project already has a skill called "+name+".")
		case !isMine:
			return refuse("no_such_skill", "You have no skill called "+name+" on all your computers.")
		case sk != nil:
			return vaultPlaceOutcome{Moved: true, Message: name + " is already in this project."}, nil
		}
		pkg, err := mySkillGet(ctx, person, saved.Slug)
		if err == nil {
			err = installMySkill(ctx, ws, workspace, saved.Slug, pkg)
		}
		if err != nil {
			return fail(err)
		}
		invalidateWorkspaceCompanySkillSync(workspace)
		autoSelectInstalledWorkspaceSkills(ctx, workspace, saved.Slug)
		return done(saved.Name + " is in this project now.")
	case "remove":
		if !isMine {
			return refuse("no_such_skill", "You have no skill called "+name+" on all your computers.")
		}
		if err := mySkillRemove(ctx, person, saved.Slug); err != nil {
			return fail(err)
		}
		return done(saved.Name + " is off all your computers now. Projects that use it keep their copy.")
	}
	return refuse("bad_place", "Choose all (all your computers), mac (this Mac only), add (into this project) or remove.")
}

// POST /api/skills/{name}/place?workspace_path= {"place", "replace"}
func skillPlaceHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Place   string `json:"place"`
		Replace bool   `json:"replace"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
		writeUsersError(w, http.StatusBadRequest, "Choose where the skill can be used.")
		return
	}
	out, err := setSkillPlace(r.Context(), mySkillsPerson(r.Context()), r.URL.Query().Get("workspace_path"), mux.Vars(r)["name"], in.Place, in.Replace)
	if err != nil {
		writeUsersError(w, http.StatusConflict, err.Error())
		return
	}
	writeUsersJSON(w, http.StatusOK, out)
}

// mySkillsPerson is whose skills a request or a chat's turn is about.
func mySkillsPerson(ctx context.Context) string {
	claims := GetUserFromContext(ctx)
	if claims == nil || claims.AccessToken != nil {
		return ""
	}
	return strings.TrimSpace(claims.UserID)
}

// mySkillsNote is what list_skills adds about skills on all the person's computers.
func mySkillsNote(available []skills.MySkill) string {
	if len(available) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n## On all the person's computers, not in this project (%d)\nAdd one with skills action=set_place, folder_name=<slug>, place=add.\n", len(available))
	for _, s := range available {
		fmt.Fprintf(&sb, "- **%s** (%s): %s\n", s.Name, s.Slug, s.Description)
	}
	return sb.String()
}
