package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// `server add-user` creates an account the way the Users panel does, for an administrator working on
// the host (deploy/common/provision-slots.sh adduser calls it, then assigns a slot).
// Signing in creates an account only on an OIDC server with a required group (#7299); elsewhere this is how a person gets one.
var addUserCmd = &cobra.Command{
	Use:   "add-user",
	Short: "Add a person to the user directory (an account an administrator provisions)",
	Long: `Adds a person by email with a role and products, using the same rules as the Users panel.
Prints one JSON line with the account's id. An email already in the directory is not an error: the
existing account is printed again, so the command is safe to repeat.

--teams puts the person in those company Teams, making any Team that doesn't exist yet (where company
Teams are switched on; elsewhere the command refuses it). Repeating it with an existing email adds the
existing account to the Teams.

Run it with the service environment loaded (the deployment's .env), with the workspace service up.`,
	RunE: runAddUser,
}

func init() { addUserFlags(addUserCmd) }

func addUserFlags(c *cobra.Command) {
	c.Flags().String("email", "", "The person's email address (their sign-in)")
	c.Flags().String("username", "", "Username (defaults to the email address)")
	c.Flags().String("role", UserRoleMember, "admin or member")
	c.Flags().String("products", "work", "Comma-separated products the account may use")
	c.Flags().String("experience-mode", "", "Default UI profile: basic or expert (default: expert)")
	c.Flags().String("teams", "", "Comma-separated company Teams to put the person in, such as Engineering,QA (made when missing)")
}

// addDirectoryUser appends a new account to dir, or returns the existing one for that email.
func addDirectoryUser(dir *userDirectory, email, username, role string, products []string) (rec UserRecord, created bool, err error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return UserRecord{}, false, fmt.Errorf("a valid email address is required")
	}
	if existing := dir.byEmail(email); existing != nil {
		return *existing, false, nil
	}
	username = strings.TrimSpace(username)
	if username == "" {
		username = email
	}
	if !validUsername(username) {
		return UserRecord{}, false, errUsernameInvalid
	}
	if dir.byUsername(username) != nil {
		return UserRecord{}, false, fmt.Errorf("a user with the username %q already exists", username)
	}
	if msg := adminEmailError(dir, email, ""); msg != "" {
		return UserRecord{}, false, fmt.Errorf("%s", msg)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rec = UserRecord{ID: userIDForUsername(username), Username: username, Email: email, Products: []string{}, CreatedAt: now, UpdatedAt: now}
	if err := applyRoleWrite(&rec, userWriteRequest{Role: &role}); err != nil {
		return UserRecord{}, false, err
	}
	rec.Products = normalizeProducts(products)
	dir.Users = append(dir.Users, rec)
	return rec, true, nil
}

func runAddUser(cmd *cobra.Command, _ []string) error {
	userDirectoryMutationMu.Lock()
	defer userDirectoryMutationMu.Unlock()
	email, _ := cmd.Flags().GetString("email")
	username, _ := cmd.Flags().GetString("username")
	role, _ := cmd.Flags().GetString("role")
	productList, _ := cmd.Flags().GetString("products")
	rawMode, _ := cmd.Flags().GetString("experience-mode")
	experienceMode, ok := normalizeExperienceMode(rawMode)
	if !ok {
		return fmt.Errorf("experience-mode must be basic or expert")
	}
	// Teams are checked before the account is made, so a refusal leaves nothing half done (#8127).
	teamList, _ := cmd.Flags().GetString("teams")
	teams, err := cleanCompanyTeamNames(splitCompanyTeamNames(teamList))
	if err != nil {
		return err
	}
	if len(teams) > 0 && !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "person_teams_add_user")
		return fmt.Errorf("%s", companyTeamsOffForPeople)
	}
	var products []string
	for _, p := range strings.Split(productList, ",") {
		if p = strings.TrimSpace(p); p != "" {
			products = append(products, p)
		}
	}
	// The directory is one file the running server also writes (a first sign-in), by read-modify-write
	// with no lock shared across processes. So the add is checked after it is saved, and redone from a
	// fresh read when another write replaced the file between our read and our save.
	var rec UserRecord
	var created bool
	for attempt := 0; ; attempt++ {
		dir, err := readUserDirectoryFile()
		if err != nil {
			return fmt.Errorf("read the user directory: %w", err)
		}
		rec, created, err = addDirectoryUser(dir, email, username, role, products)
		if err != nil {
			return err
		}
		if !created {
			break
		}
		if experienceMode != "" {
			dir.Users[len(dir.Users)-1].ExperienceMode = experienceMode
			rec.ExperienceMode = experienceMode
		}
		if err := saveUserDirectory(dir); err != nil {
			return fmt.Errorf("save the user directory: %w", err)
		}
		after, err := readUserDirectoryFile()
		if err == nil && after.byEmail(rec.Email) != nil {
			break
		}
		if attempt >= 2 {
			return fmt.Errorf("the user directory changed while saving; the account was not confirmed, run the command again")
		}
		time.Sleep(300 * time.Millisecond)
	}
	out := map[string]any{
		"id": rec.ID, "username": rec.Username, "email": rec.Email, "role": roleForRecord(&rec), "products": rec.Products, "experience_mode": rec.ExperienceMode, "created": created,
	}
	if len(teams) > 0 {
		if _, err := setPersonCompanyTeams("", rec.ID, teams, false, "add_user"); err != nil {
			return fmt.Errorf("the account is saved, but its Teams could not be saved (run the command again): %w", err)
		}
		out["teams"] = teams
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
}
