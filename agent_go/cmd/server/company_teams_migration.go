package server

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/spf13/cobra"
)

// One-off migration of project Teams to company Teams (#8127, Phase 2a; owner, 14 Dec, spec deployments
// docs/teams-and-projects.md "Migration"). Delete this file once every server has run it.
//
// Each project Team (team-folders/<project>/team.json) is read with the server's own reader and gets one rule:
//
//	1  switched on, with people, used by more than its own project: a company Team with the same name and people (joined
//	   and invited), added to the People of its own project and of every online project that used it;
//	2  switched on, with people, used only by its own project: its people (joined and invited) become that project's
//	   direct Members (the owner record's users);
//	3  empty or switched off: nothing is made and the record is left as it is;
//	mac_kept  its own project lives on a Mac (or is no online project here): its people stay in team.json. Since Phase 4
//	   a Mac project's People are its team.json people (its direct People) plus its company Teams, and its invites
//	   from before the flag count as direct People (decided 15 Dec, as rule 2's invites); apply clears their invited
//	   mark so team.json says they joined, and verify counts them as access added on purpose.
//	unreadable  a record the server's reader refuses (it grants nothing): left as it is.
//
// For rules 1 and 2 the people and invites are taken out of team.json, and for mac_kept only the invites' invited mark;
// its folder, repos, chats, agents and every other field stay. Run it with the service environment loaded, the app server stopped and the workspace service up (the
// user directory is read through it), like `server add-user`.
//
//	server company-teams-migrate census                      read only: one line per Team (stderr) and a draft
//	                                                         person,teams CSV for the owner to confirm (stdout)
//	server company-teams-migrate apply BACKUP_DIR [--assign people.csv]
//	server company-teams-migrate verify BACKUP_DIR           who can open which project, before == after
//
// apply backs up every team.json, ownership/projects.json and company-teams/teams.json to BACKUP_DIR first, records who
// can open which project, applies the rules (and --assign), then verifies. Any lost access, or access gained that the
// rules don't explain (people added on purpose: invites, rule 2's people, a Mac project's joined invites, Team members
// in their Team's projects), puts the backup back and exits nonzero.

func init() {
	root := &cobra.Command{Use: "company-teams-migrate", Short: "One-off: move project Teams to company Teams and project People (#8127)", Hidden: true}
	root.AddCommand(&cobra.Command{Use: "census", Short: "Read only: each Team's rule, and a draft person,teams CSV", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return companyTeamsMigrationCensus(cmd.OutOrStdout(), cmd.ErrOrStderr())
		}})
	apply := &cobra.Command{Use: "apply BACKUP_DIR", Short: "Back up, apply the rules (and --assign), then verify", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			assign, _ := cmd.Flags().GetString("assign")
			return companyTeamsMigrationApply(args[0], assign, cmd.ErrOrStderr())
		}}
	apply.Flags().String("assign", "", "CSV of person,teams (email or user id; Team names comma-separated) to put people in company Teams, made when missing")
	root.AddCommand(apply, &cobra.Command{Use: "verify BACKUP_DIR", Short: "Who can open which project: now against the backup's record", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return companyTeamsMigrationVerify(args[0], cmd.ErrOrStderr())
		}})
	ServerCmd.AddCommand(root)
}

// ctmTeam is one project Team as the migration sees it.
type ctmTeam struct {
	ID      string // the Team's ID: its own project's ID
	Name    string
	Owner   string
	On      bool
	Joined  []string
	Invited []string
	Linked  []string // the other online projects that use it
	Rule    string
}

func (t ctmTeam) people() []string {
	out := []string{}
	for _, id := range append(append([]string{t.Owner}, t.Joined...), t.Invited...) {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// ctmOnlineRecord is the owner record of a project that lives on this server, the only kind with a People list.
func ctmOnlineRecord(project string) (projectOwnerRecord, bool) {
	rec, ok := crewOwnerRecord(project)
	return rec, ok && crewLivesOnServer(project)
}

func ctmTeams() ([]ctmTeam, error) {
	state, err := crewroot.StateRoot()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(state, "team-folders", "*", "team.json"))
	if err != nil {
		return nil, err
	}
	out := []ctmTeam{}
	for _, file := range files {
		project := filepath.Base(filepath.Dir(file))
		t, err := readCrewTeamRecord(project)
		if err != nil {
			// The server skips a record it can't read too, so it grants nothing either way: left as it is.
			out = append(out, ctmTeam{ID: project, Rule: "unreadable"})
			continue
		}
		team := ctmTeam{ID: project, Name: strings.TrimSpace(t.Name), Owner: t.OwnerID, On: t.On}
		for _, p := range t.People {
			switch {
			case p.UserID == "" || p.UserID == t.OwnerID:
			case p.Invited:
				team.Invited = append(team.Invited, p.UserID)
			default:
				team.Joined = append(team.Joined, p.UserID)
			}
		}
		for _, p := range t.Projects {
			if p.ProjectID != "" && p.ProjectID != project && !slices.Contains(team.Linked, p.ProjectID) {
				team.Linked = append(team.Linked, p.ProjectID)
			}
		}
		_, ownOnline := ctmOnlineRecord(project)
		switch {
		case !team.On || len(team.Joined)+len(team.Invited) == 0:
			team.Rule = "3"
		case !ownOnline:
			team.Rule = "mac_kept"
		case len(team.Linked) > 0:
			team.Rule = "1"
		default:
			team.Rule = "2"
		}
		out = append(out, team)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func ctmID8(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ctmMacInvites are a mac_kept Team's invites that apply joins: those of a Mac project with an owner record here (the
// People resolver reads them as direct People). A Team with no project record keeps its invites.
func ctmMacInvites(t ctmTeam) []string {
	if t.Rule != "mac_kept" {
		return nil
	}
	if _, ok := crewOwnerRecord(t.ID); !ok {
		return nil
	}
	return t.Invited
}

// ctmCompanyTeamName is the company Team's name for a rule 1 Team: its own name, else its project's.
func ctmCompanyTeamName(t ctmTeam) string {
	name := t.Name
	if name == "" {
		name = crewTeamProjectName(t.ID)
	}
	name = strings.NewReplacer(",", " ", "\n", " ", "\r", " ", "\t", " ").Replace(name)
	if r := []rune(strings.TrimSpace(name)); len(r) > companyTeamNameMax {
		name = string(r[:companyTeamNameMax])
	}
	return strings.TrimSpace(name)
}

func companyTeamsMigrationCensus(out, errOut io.Writer) error {
	teams, err := ctmTeams()
	if err != nil {
		return err
	}
	suggested := map[string][]string{}
	for _, t := range teams {
		linked := []string{}
		for _, id := range t.Linked {
			linked = append(linked, ctmID8(id))
		}
		line := fmt.Sprintf("team=%s on=%t joined=%d invited=%d linked=%s rule=%s", ctmID8(t.ID), t.On, len(t.Joined), len(t.Invited), strings.Join(linked, ","), t.Rule)
		if t.Rule == "mac_kept" {
			line += fmt.Sprintf(" invites=%d", len(ctmMacInvites(t))) // apply joins them
		}
		fmt.Fprintln(errOut, line)
		if t.Rule == "1" {
			for _, id := range t.people() {
				suggested[id] = append(suggested[id], ctmCompanyTeamName(t))
			}
		}
	}
	dir, err := loadUserDirectory()
	if err != nil {
		return fmt.Errorf("read the user directory: %w", err)
	}
	w := csv.NewWriter(out)
	_ = w.Write([]string{"person", "teams"})
	for _, u := range dir.Users {
		if u.Disabled {
			continue
		}
		_ = w.Write([]string{firstNonEmptyTrimmed(u.Email, u.ID), strings.Join(suggested[u.ID], ",")})
	}
	w.Flush()
	return w.Error()
}

// --- Who can open which project, with the server's own resolver: the main owner, or a co-owner, User or Team Member
// (direct, through a project Team's link, through a company Team, or a Mac project's Team).

type ctmAccess map[string]bool // "<user>\t<project>"

func ctmAccessNow() (ctmAccess, error) {
	dir, err := loadUserDirectory()
	if err != nil {
		return nil, fmt.Errorf("read the user directory: %w", err)
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil, err
	}
	access := ctmAccess{}
	for _, u := range dir.Users {
		set := buildCrewCallerTeamProjectSet(u.ID)
		for _, rec := range records {
			if rec.Product != crewProfileID || rec.ProjectID == "" {
				continue
			}
			root := firstNonEmptyTrimmed(rec.CanonicalRoot, workspaceref.SharedProjectPath(rec.Folder))
			if rec.OwnerID == u.ID || crewIsCoOwnerWithTeamSet(root, u.ID, set) {
				access[u.ID+"\t"+rec.ProjectID] = true
			}
		}
	}
	return access, nil
}

// ctmDiff lists lost access, and gained access the migration doesn't explain.
func ctmDiff(before, after, expected ctmAccess) []string {
	out := []string{}
	for key := range before {
		if !after[key] {
			user, project, _ := strings.Cut(key, "\t")
			out = append(out, fmt.Sprintf("lost person=%s project=%s", logUsernameForUserID(user), project))
		}
	}
	for key := range after {
		if !before[key] && !expected[key] {
			user, project, _ := strings.Cut(key, "\t")
			out = append(out, fmt.Sprintf("gained person=%s project=%s", logUsernameForUserID(user), project))
		}
	}
	sort.Strings(out)
	return out
}

// ctmRecord is what apply keeps next to the backup for verify.
type ctmRecord struct {
	Before   []string `json:"before"`
	Expected []string `json:"expected"`
	// HadCompanyTeams: the company Teams file existed before (a restore removes one the migration made).
	HadCompanyTeams bool `json:"had_company_teams"`
}

func (a ctmAccess) keys() []string {
	out := make([]string, 0, len(a))
	for key := range a {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func ctmAccessOf(keys []string) ctmAccess {
	a := ctmAccess{}
	for _, key := range keys {
		a[key] = true
	}
	return a
}

// --- Backup and restore: plain file copies.

type ctmFiles struct {
	state, registry, companyTeams string
}

func ctmPaths() (ctmFiles, error) {
	state, err := crewroot.StateRoot()
	if err != nil {
		return ctmFiles{}, err
	}
	teams, err := companyTeamsPath()
	if err != nil {
		return ctmFiles{}, err
	}
	return ctmFiles{state: state, registry: defaultProjectOwners().path(), companyTeams: teams}, nil
}

func ctmCopy(from, to string) error {
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.WriteFile(to, raw, 0o600)
}

// ctmRestoreFile writes a backed-up file back in place, atomically, keeping the live file's mode.
func ctmRestoreFile(from, to string) error {
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(to); err == nil {
		mode = info.Mode().Perm()
	}
	return ctmWriteAtomic(to, raw, mode)
}

func ctmWriteAtomic(path string, raw []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".migrate-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(raw)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, mode)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// ctmBackup copies every team.json (the only Team files the migration changes; the Teams' shared folder contents are
// not touched), the owner registry and the company Teams file into backup.
func ctmBackup(files ctmFiles, backup string) (bool, error) {
	teamFiles, err := filepath.Glob(filepath.Join(files.state, "team-folders", "*", "team.json"))
	if err != nil {
		return false, err
	}
	for _, file := range teamFiles {
		if err := ctmCopy(file, filepath.Join(backup, "team-folders", filepath.Base(filepath.Dir(file)), "team.json")); err != nil {
			return false, err
		}
	}
	if err := ctmCopy(files.registry, filepath.Join(backup, "ownership", projectOwnerRegistryFile)); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	had := true
	if err := ctmCopy(files.companyTeams, filepath.Join(backup, companyTeamsDir, companyTeamsFileName)); err != nil {
		if !os.IsNotExist(err) {
			return false, err
		}
		had = false
	}
	return had, nil
}

func ctmRestore(files ctmFiles, backup string, hadCompanyTeams bool) error {
	var errs []error
	teamFiles, _ := filepath.Glob(filepath.Join(backup, "team-folders", "*", "team.json"))
	for _, file := range teamFiles {
		errs = append(errs, ctmRestoreFile(file, filepath.Join(files.state, "team-folders", filepath.Base(filepath.Dir(file)), "team.json")))
	}
	if _, err := os.Stat(filepath.Join(backup, "ownership", projectOwnerRegistryFile)); err == nil {
		errs = append(errs, ctmRestoreFile(filepath.Join(backup, "ownership", projectOwnerRegistryFile), files.registry))
	}
	if hadCompanyTeams {
		errs = append(errs, ctmRestoreFile(filepath.Join(backup, companyTeamsDir, companyTeamsFileName), files.companyTeams))
	} else if err := os.Remove(files.companyTeams); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	companyTeamsStore.Lock()
	companyTeamsStore.path = ""
	companyTeamsStore.Unlock()
	return errors.Join(errs...)
}

// ctmStripPeople takes the people and invites out of a migrated Team's team.json (rules 1 and 2).
func ctmStripPeople(project string) error {
	return ctmRewritePeople(project, func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage("[]"), nil })
}

// ctmJoinInvites clears the invited mark of every person in a Mac project's team.json (mac_kept): its invites join.
func ctmJoinInvites(project string) error {
	return ctmRewritePeople(project, func(raw json.RawMessage) (json.RawMessage, error) {
		var people []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &people); err != nil {
			return nil, err
		}
		for _, p := range people {
			delete(p, "invited")
		}
		return json.Marshal(people)
	})
}

// ctmRewritePeople rewrites the people of a Team's team.json with change. Every other field stays, in its saved order
// (the Team header reader relies on it, #7141); the revision moves on so readers see the change.
func ctmRewritePeople(project string, change func(json.RawMessage) (json.RawMessage, error)) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "team.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("team %s: not a JSON object", ctmID8(project))
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		switch key {
		case "people":
			if value, err = change(value); err != nil {
				return fmt.Errorf("team %s people: %w", ctmID8(project), err)
			}
		case "revision":
			var n uint64
			if err := json.Unmarshal(value, &n); err == nil {
				value = json.RawMessage(fmt.Sprint(n + 1))
			}
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		name, _ := json.Marshal(key)
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, buf.Bytes(), "", "  "); err != nil {
		return err
	}
	pretty.WriteByte('\n')
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return ctmWriteAtomic(path, pretty.Bytes(), mode)
}

// ctmAssignRow is one person,teams row of --assign.
type ctmAssignRow struct {
	person string
	teams  []string
}

func ctmReadAssign(path string) ([]ctmAssignRow, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("--assign: %w", err)
	}
	out := []ctmAssignRow{}
	for i, row := range rows {
		if len(row) == 0 || i == 0 && strings.EqualFold(strings.TrimSpace(row[0]), "person") {
			continue
		}
		if len(row) < 2 || strings.TrimSpace(row[1]) == "" {
			continue // no Team suggested or confirmed for this person
		}
		person, ok := resolveCrewPerson(row[0])
		if !ok {
			return nil, fmt.Errorf("--assign line %d: no account for %q", i+1, strings.TrimSpace(row[0]))
		}
		teams, err := cleanCompanyTeamNames(splitCompanyTeamNames(row[1]))
		if err != nil {
			return nil, fmt.Errorf("--assign line %d: %w", i+1, err)
		}
		out = append(out, ctmAssignRow{person: person.ID, teams: teams})
	}
	return out, nil
}

func companyTeamsMigrationApply(backup, assignPath string, errOut io.Writer) error {
	if !companyTeamsOn() {
		return errors.New("company Teams are off on this installation (a server at the test ring); switch the flag on first")
	}
	backup, err := filepath.Abs(strings.TrimSpace(backup))
	if err != nil {
		return err
	}
	files, err := ctmPaths()
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(filepath.Join(files.state, "team-folders"), backup); err == nil && !strings.HasPrefix(rel, "..") {
		return errors.New("keep the backup outside team-folders")
	}
	if entries, err := os.ReadDir(backup); err == nil && len(entries) > 0 {
		return fmt.Errorf("the backup folder %s is not empty; give a new one", backup)
	}
	if err := os.MkdirAll(backup, 0o700); err != nil {
		return err
	}
	teams, err := ctmTeams()
	if err != nil {
		return err
	}
	assign, err := ctmReadAssign(assignPath)
	if err != nil {
		return err
	}
	had, err := ctmBackup(files, backup)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	before, err := ctmAccessNow()
	if err != nil {
		return err
	}
	expected := ctmAccess{}
	expect := func(people []string, project string) {
		for _, id := range people {
			expected[id+"\t"+project] = true
		}
	}
	fail := func(cause error) error {
		if rerr := ctmRestore(files, backup, had); rerr != nil {
			return fmt.Errorf("%w; restoring the backup also failed (copy %s back by hand): %v", cause, backup, rerr)
		}
		return fmt.Errorf("%w; the backup was put back", cause)
	}
	for _, t := range teams {
		switch t.Rule {
		case "1":
			people := t.people()
			name := ctmCompanyTeamName(t)
			var teamID string
			err := changeCompanyTeams(func(current []companyTeam) ([]companyTeam, bool, error) {
				unique := name
				for n := 2; slices.ContainsFunc(current, func(c companyTeam) bool { return strings.EqualFold(c.Name, unique) }); n++ {
					unique = fmt.Sprintf("%s %d", name, n)
				}
				id, err := newCompanyTeamID()
				if err != nil {
					return nil, false, err
				}
				teamID = id
				return append(slices.Clone(current), companyTeam{ID: id, Name: unique, Members: people, CreatedBy: t.Owner, CreatedAt: time.Now().UTC().Format(time.RFC3339)}), true, nil
			})
			if err != nil {
				return fail(fmt.Errorf("team %s: %w", ctmID8(t.ID), err))
			}
			log.Printf("[COMPANY_TEAMS] event=created team=%s project= actor=admin_on_host person= people=%d source=migration from=%s", teamID, len(people), t.ID)
			for _, project := range append([]string{t.ID}, t.Linked...) {
				rec, ok := ctmOnlineRecord(project)
				if !ok {
					log.Printf("[COMPANY_TEAMS] event=migrated project=%s team=%s company_team=%s rule=1 people=0 invites_added=0 skipped=not_online", project, t.ID, teamID)
					continue
				}
				if _, err := defaultProjectOwners().SetCompanyTeam(rec.Product, rec.Folder, teamID, true); err != nil {
					return fail(fmt.Errorf("project %s: %w", project, err))
				}
				expect(people, project)
				log.Printf("[COMPANY_TEAMS] event=migrated project=%s team=%s company_team=%s rule=1 people=%d invites_added=%d", project, t.ID, teamID, len(people), len(t.Invited))
			}
		case "2":
			rec, _ := ctmOnlineRecord(t.ID)
			added, invites := 0, 0
			for _, id := range append(slices.Clone(t.Joined), t.Invited...) {
				// A co-owner keeps their place: adding them as a User would take their co-owner seat away.
				if id == rec.OwnerID || slices.Contains(rec.CoOwners, id) {
					continue
				}
				changed, err := defaultProjectOwners().AddUser(rec.Product, rec.Folder, id)
				if err != nil {
					return fail(fmt.Errorf("project %s: %w", t.ID, err))
				}
				if changed {
					added++
					if slices.Contains(t.Invited, id) {
						invites++
					}
				}
				expect([]string{id}, t.ID)
			}
			log.Printf("[COMPANY_TEAMS] event=migrated project=%s team=%s company_team= rule=2 people=%d invites_added=%d", t.ID, t.ID, added, invites)
		case "mac_kept":
			// Its invites join as direct People, as rule 2's do (decided 15 Dec); everyone else stays as they are.
			invites := ctmMacInvites(t)
			if len(invites) > 0 {
				if err := ctmJoinInvites(t.ID); err != nil {
					return fail(fmt.Errorf("team %s: %w", ctmID8(t.ID), err))
				}
				expect(invites, t.ID)
			}
			log.Printf("[COMPANY_TEAMS] event=migrated project=%s team=%s rule=mac_kept invites_joined=%d", t.ID, t.ID, len(invites))
			continue
		default:
			log.Printf("[COMPANY_TEAMS] event=migrated project=%s team=%s company_team= rule=%s people=0 invites_added=0 kept=true", t.ID, t.ID, t.Rule)
			continue
		}
		if err := ctmStripPeople(t.ID); err != nil {
			return fail(fmt.Errorf("team %s: %w", ctmID8(t.ID), err))
		}
	}
	for _, row := range assign {
		if _, err := setPersonCompanyTeams("", row.person, row.teams, false, "migration"); err != nil {
			return fail(fmt.Errorf("--assign %s: %w", logUsernameForUserID(row.person), err))
		}
	}
	if len(assign) > 0 {
		current, err := readCompanyTeams()
		if err != nil {
			return fail(err)
		}
		records, err := defaultProjectOwners().All()
		if err != nil {
			return fail(err)
		}
		for _, row := range assign {
			for _, name := range row.teams {
				at := slices.IndexFunc(current, func(c companyTeam) bool { return strings.EqualFold(c.Name, name) })
				if at < 0 {
					continue
				}
				for _, rec := range records {
					if rec.ProjectID != "" && slices.Contains(rec.CompanyTeams, current[at].ID) {
						expect([]string{row.person}, rec.ProjectID)
					}
				}
			}
		}
	}
	record := ctmRecord{Before: before.keys(), Expected: expected.keys(), HadCompanyTeams: had}
	raw, _ := json.MarshalIndent(record, "", "  ")
	if err := os.WriteFile(filepath.Join(backup, "access.json"), raw, 0o600); err != nil {
		return fail(err)
	}
	after, err := ctmAccessNow()
	if err != nil {
		return fail(err)
	}
	if diffs := ctmDiff(before, after, expected); len(diffs) > 0 {
		for _, d := range diffs {
			fmt.Fprintln(errOut, d)
		}
		return fail(fmt.Errorf("%d access differences after the migration", len(diffs)))
	}
	fmt.Fprintf(errOut, "applied: teams=%d backup=%s verify=ok\n", len(teams), backup)
	return nil
}

func companyTeamsMigrationVerify(backup string, errOut io.Writer) error {
	if !companyTeamsOn() {
		return errors.New("company Teams are off on this installation; verify counts them, so switch the flag on first")
	}
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(backup), "access.json"))
	if err != nil {
		return fmt.Errorf("read the backup's access record: %w", err)
	}
	var record ctmRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return err
	}
	after, err := ctmAccessNow()
	if err != nil {
		return err
	}
	diffs := ctmDiff(ctmAccessOf(record.Before), after, ctmAccessOf(record.Expected))
	for _, d := range diffs {
		fmt.Fprintln(errOut, d)
	}
	if len(diffs) > 0 {
		return fmt.Errorf("%d access differences", len(diffs))
	}
	fmt.Fprintf(errOut, "verify=ok access=%d\n", len(after))
	return nil
}
