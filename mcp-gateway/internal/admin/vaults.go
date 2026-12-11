package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/catalog"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/store"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/upstream"
)

// Vault routes (PLAT-507, PLAT-856-400). These routes are service-only: the host calls them with the shared service
// credential and the person it already authenticated (X-CapLayer-Actor, with X-Vault-Platform-User: 1), exactly as the
// runtime routes do. The administrator console cannot reach them. Every change is checked against the vault's owners
// inside the store, so a caller can only act on their own personal vault or a project vault they own.
func (a *Admin) vaultRoutes(mux *http.ServeMux) {
	actorOf := func(r *http.Request) (string, error) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("X-Vault-Platform-User") != "1" {
			return "", errors.New("service call with a validated person required")
		}
		actor := strings.TrimSpace(r.Header.Get("X-CapLayer-Actor"))
		if actor == "" {
			return "", errors.New("person required")
		}
		if err := a.bindPlatformUser(r); err != nil {
			return "", errors.New("unknown person")
		}
		return actor, nil
	}
	route := func(pattern string, handler func(w http.ResponseWriter, r *http.Request, actor string)) {
		mux.HandleFunc(pattern, a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			actor, err := actorOf(r)
			if err != nil {
				writeErr(w, http.StatusForbidden, err)
				return
			}
			handler(w, r, actor)
		}))
	}
	decode := func(w http.ResponseWriter, r *http.Request, into any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(into); err != nil {
			writeErr(w, 400, err)
			return false
		}
		return true
	}

	route("/api/project-vaults", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			WorkspaceRoot string `json:"workspace_root"`
		}
		if !decode(w, r, &in) {
			return
		}
		root := strings.TrimSpace(in.WorkspaceRoot)
		if root == "" || len(root) > 4096 {
			writeErr(w, 400, errors.New("project root required"))
			return
		}
		if strings.HasPrefix(root, store.CrewVaultRootPrefix) {
			writeErr(w, 400, errors.New("Crew vaults must use the Crew vault route"))
			return
		}
		sum := sha256.Sum256([]byte(root))
		id := "v-" + hex.EncodeToString(sum[:12])
		parts := strings.Split(strings.TrimRight(root, "/"), "/")
		name := parts[len(parts)-1]
		if len(name) > 90 {
			name = name[:90]
		}
		if err := a.Store.EnsureProjectVault(a.WorkspaceID, actor, id, root, name); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]string{"id": id})
	})
	// A server Crew's vault (decisions log, 22 Nov), for the host only: it names the Crew and its owners (main owner and
	// co-owners) after its own Crew checks, and the owners are set exactly.
	mux.HandleFunc("/api/admin/crew-vaults", a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Platform-User") == "1" {
			writeErr(w, http.StatusForbidden, errors.New("host only"))
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			ProjectID string   `json:"project_id"`
			Name      string   `json:"name"`
			Owners    []string `json:"owners"`
		}
		if !decode(w, r, &in) {
			return
		}
		project := strings.TrimSpace(in.ProjectID)
		if project == "" || len(project) > 200 {
			writeErr(w, 400, errors.New("crew required"))
			return
		}
		root := store.CrewVaultRootPrefix + project
		sum := sha256.Sum256([]byte(root))
		id := "v-" + hex.EncodeToString(sum[:12])
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = "Crew vault"
		}
		if len(name) > 90 {
			name = name[:90]
		}
		created, err := a.Store.EnsureCrewVault(a.WorkspaceID, id, root, name, in.Owners)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"id": id, "created": created})
	}))
	// A Team vault's membership follows its Team roster, for the host only (never reachable by browser/admin actors).
	mux.HandleFunc("/api/admin/team-vaults/{id}/members", a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Platform-User") == "1" || strings.TrimSpace(r.Header.Get("X-CapLayer-Actor")) != "" {
			writeErr(w, http.StatusForbidden, errors.New("host only"))
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Owner   string   `json:"owner"`
			Members []string `json:"members"`
		}
		if !decode(w, r, &in) {
			return
		}
		vaultID := strings.TrimSpace(r.PathValue("id"))
		members, err := a.Store.SyncTeamVaultMembers(a.WorkspaceID, vaultID, strings.TrimSpace(in.Owner), in.Members)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		a.Store.AppendPolicyEvent(a.WorkspaceID, store.PolicyEvent{At: time.Now().UTC(), Actor: "host", Action: "sync_team_vault_members", GroupID: vaultID})
		log.Printf("[VAULT_ADMIN] action=sync_team_vault_members vault=%s owner=%s members=%d", vaultID, strings.TrimSpace(in.Owner), len(members))
		writeJSON(w, 200, map[string]any{"members": members})
	}))
	// One-off conversion of person-created vaults (PLAT-856-400), for the administrator: list them, then apply a plan.
	mux.HandleFunc("/api/admin/person-vaults", a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Platform-User") == "1" {
			writeErr(w, http.StatusForbidden, errors.New("administrator only"))
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, map[string]any{"vaults": a.Store.PersonVaults(a.WorkspaceID)})
		case http.MethodPost:
			var in struct {
				Plan []store.VaultConversion `json:"plan"`
			}
			if !decode(w, r, &in) {
				return
			}
			if err := a.Store.ConvertPersonVaults(a.WorkspaceID, in.Plan); err != nil {
				writeErr(w, 400, err)
				return
			}
			writeJSON(w, 200, map[string]any{"converted": len(in.Plan)})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	route("/api/vaults", func(w http.ResponseWriter, r *http.Request, actor string) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, map[string]any{"vaults": a.Store.VaultsFor(a.WorkspaceID, actor)})
		case http.MethodPost:
			// The person's one personal vault, created the first time; there are no other vaults to create.
			var b [6]byte
			if _, err := rand.Read(b[:]); err != nil {
				writeErr(w, 500, err)
				return
			}
			id, err := a.Store.EnsurePersonalVault(a.WorkspaceID, actor, "v-"+hex.EncodeToString(b[:]))
			if err != nil {
				writeErr(w, 400, err)
				return
			}
			writeJSON(w, 200, map[string]string{"id": id})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	route("/api/vaults/{id}", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		for _, v := range a.Store.VaultsFor(a.WorkspaceID, actor) {
			if v.Group.ID == r.PathValue("id") {
				writeJSON(w, 200, v)
				return
			}
		}
		writeErr(w, 404, errors.New("unknown vault"))
	})

	// A vault connection is created from the catalog only (a server that needs a sign-in cannot be created from a bare
	// URL), through the same checks as a platform one, and is the vault's from the moment it exists.
	route("/api/vaults/{id}/connectors", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		vault := r.PathValue("id")
		if !a.Store.VaultOwnedBy(actor, vault) {
			writeErr(w, 403, errors.New("only an owner of this vault can do that"))
			return
		}
		var in struct {
			Provider, Label, Slug, Name, URL, Credential, AuthScheme, Transport string
			Import                                                              bool
			OAuth                                                               bool
		}
		if !decode(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		var c store.Connector
		var err error
		switch {
		case in.Import:
			if in.Credential != "" {
				if err = validateConnectorCredential(in.Credential, in.AuthScheme); err != nil {
					writeErr(w, 400, err)
					return
				}
			}
			if err = a.Gateway.ValidateUpstreamURL(in.URL); err == nil {
				key := catalog.Key(in.Name)
				if key == "" {
					key = "imported"
				}
				oauthServer := ""
				if in.OAuth {
					oauthServer = "custom:" + key
				}
				c, err = a.addConnectorRowFor(vault, key, in.Label, in.Slug, in.URL, oauthServer)
				if err == nil && in.Credential != "" {
					err = validateConnectorCredential(in.Credential, in.AuthScheme)
					if err == nil {
						c.AuthScheme = in.AuthScheme
						a.Store.AddConnector(c)
						a.Store.SetConnectorBearer(c.ID, in.Credential)
					}
				}
			}
		case in.Transport == upstream.CommandTransport:
			c, err = a.addConnectorCommandFor(ctx, vault, in.Name, in.Label, in.Slug, in.Credential)
		case in.URL != "":
			c, err = a.addConnectorCustomFor(ctx, vault, in.Name, in.Label, in.Slug, in.URL, in.Credential, in.AuthScheme, in.Transport)
		default:
			c, err = a.addConnectorFromCatalogFor(ctx, vault, in.Provider, in.Label, in.Slug)
		}
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		if in.Transport != "" && in.Transport != "http" && in.Transport != "sse" && in.Transport != upstream.CommandTransport {
			_ = a.DeleteConnector(c.ID)
			writeErr(w, 400, errors.New("transport must be http or sse"))
			return
		}
		if in.Transport != "" {
			c.Transport = in.Transport
		}
		if in.Import && !in.OAuth {
			c.Status = store.StatusPending
		}
		a.Store.AddConnector(c)
		if err := a.Store.VaultAttachConnector(actor, vault, c.ID); err != nil {
			// Never leave a connection nobody can manage: undo the creation if it cannot be bound.
			_ = a.DeleteConnector(c.ID)
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 201, c)
	})
	// Copy (PLAT-746-1026): one API-key or no-login connection goes from the actor's own vault into a Team vault, inside
	// the Vault service, so the credential never reaches the host's caller or a chat. The member keeps their own
	// connection; the Team stores the key once. A personal sign-in (OAuth) is never copied: each person signs in.
	route("/api/vaults/{id}/connectors/{cid}/copy", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			ToVault string `json:"to_vault"`
			ToOwner string `json:"to_owner"`
		}
		if !decode(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		c, err := a.copyVaultConnector(ctx, actor, r.PathValue("id"), r.PathValue("cid"), in.ToVault, in.ToOwner)
		if err != nil {
			status := 400
			if errors.Is(err, errVaultCopyForbidden) {
				status = 403
			}
			writeErr(w, status, err)
			return
		}
		writeJSON(w, 201, c)
	})
	route("/api/vaults/{id}/connectors/{cid}/credentials", func(w http.ResponseWriter, r *http.Request, actor string) {
		// The host moves the person's own key-based connection to their Vault on another computer (#7107): it reads the
		// saved key once, here. A personal sign-in is never read this way, nor anything in a Crew's vault.
		if r.Method == http.MethodGet {
			vault, cid := r.PathValue("id"), r.PathValue("cid")
			if !a.Store.VaultConnectorOwnedBy(actor, vault, cid) || a.Store.IsCrewVault(vault) {
				writeErr(w, 403, errors.New("only its owner can move this connection"))
				return
			}
			c, ok := a.Store.GetConnector(cid)
			if !ok || c.OAuthServer != "" || c.OAuthCredentialID != "" || c.Transport == upstream.CommandTransport {
				writeErr(w, 400, errors.New("this connection cannot be moved with a key"))
				return
			}
			a.Store.AppendPolicyEvent(a.WorkspaceID, store.PolicyEvent{At: time.Now().UTC(), Actor: actor, Action: "read_credential_to_move", GroupID: vault, ConnectorID: cid})
			log.Printf("[VAULT_ADMIN] action=read_credential_to_move vault=%s connection=%s actor=%s", vault, cid, actor)
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]string{"Credential": a.Store.ConnectorBearer(cid), "AuthScheme": c.AuthScheme, "Transport": c.Transport})
			return
		}
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !a.Store.VaultConnectorOwnedBy(actor, r.PathValue("id"), r.PathValue("cid")) {
			writeErr(w, 403, errors.New("only a vault owner can update credentials"))
			return
		}
		var in struct{ Credential, AuthScheme string }
		if !decode(w, r, &in) {
			return
		}
		c, ok := a.Store.GetConnector(r.PathValue("cid"))
		if !ok {
			writeErr(w, 404, errors.New("unknown connector"))
			return
		}
		// A local command connection's credential is its whole launch; nothing else replaces it.
		var credErr error
		if c.Transport == upstream.CommandTransport {
			if in.AuthScheme != upstream.CommandAuthScheme {
				credErr = errors.New("a local command connection is updated with its full launch")
			} else {
				_, credErr = upstream.ParseLocalCommand(in.Credential)
			}
		} else {
			credErr = validateConnectorCredential(in.Credential, in.AuthScheme)
		}
		if credErr != nil {
			writeErr(w, 400, credErr)
			return
		}
		c.AuthScheme = in.AuthScheme
		c.OAuthServer = ""
		c.OAuthCredentialID = ""
		if err := a.Gateway.ReplaceConnectorCredentials(r.Context(), c, in.Credential); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "connected"})
	})
	// Secrets: the Vault service records only the name and who may use it; the value stays in the host's encrypted store.
	route("/api/vaults/{id}/secrets", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct{ Name string }
		if !decode(w, r, &in) {
			return
		}
		if !secretNamePattern.MatchString(in.Name) {
			writeErr(w, 400, errors.New("invalid secret name"))
			return
		}
		if err := a.Store.VaultAddSecret(actor, r.PathValue("id"), in.Name); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 201, map[string]string{"name": in.Name})
	})
	route("/api/vaults/{id}/secrets/{name}", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := a.Store.VaultRemoveSecret(actor, r.PathValue("id"), r.PathValue("name")); err != nil {
			writeErr(w, 400, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	route("/api/vaults/{id}/connectors/{cid}", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method == http.MethodPut {
			if !a.Store.VaultConnectorOwnedBy(actor, r.PathValue("id"), r.PathValue("cid")) {
				writeErr(w, 403, errors.New("only a vault owner can update this connection"))
				return
			}
			var in struct{ URL, Label string }
			if !decode(w, r, &in) {
				return
			}
			c, _ := a.Store.GetConnector(r.PathValue("cid"))
			if in.Label != "" {
				if len(in.Label) > 100 {
					writeErr(w, 400, errors.New("label too long"))
					return
				}
				c.Label = in.Label
			}
			if in.URL != "" && in.URL != c.UpstreamURL {
				if c.Transport == upstream.CommandTransport {
					writeErr(w, 400, errors.New("a local command connection has no URL to change"))
					return
				}
				if err := a.Gateway.ValidateUpstreamURL(in.URL); err != nil {
					writeErr(w, 400, err)
					return
				}
				c.UpstreamURL = in.URL
				c.OAuthServer = "custom:" + c.Provider
				c.OAuthCredentialID = c.ID
				c.Status = store.StatusAuthRequired
				c.AuthScheme = ""
				a.Gateway.ResetConnectorSession(c.ID)
				a.Store.SetConnectorBearer(c.ID, "")
			}
			a.Store.AddConnector(c)
			writeJSON(w, 200, c)
			return
		}

		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !a.Store.VaultConnectorOwnedBy(actor, r.PathValue("id"), r.PathValue("cid")) {
			writeErr(w, 403, errors.New("only an owner of this vault can remove its connections"))
			return
		}
		if err := a.DeleteConnector(r.PathValue("cid")); err != nil {
			writeErr(w, 400, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	route("/api/vaults/{id}/connectors/{cid}/sync", func(w http.ResponseWriter, r *http.Request, actor string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !a.Store.VaultConnectorOwnedBy(actor, r.PathValue("id"), r.PathValue("cid")) {
			writeErr(w, 403, errors.New("only an owner of this vault can do that"))
			return
		}
		if err := a.SyncConnector(r.Context(), r.PathValue("cid")); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "synced"})
	})
}

var errVaultCopyForbidden = errors.New("only an owner of both vaults can do that")

// copyVaultConnector copies a non-OAuth connection's upstream address, scheme and credential into toVault. The host has
// already checked that actor is a current member of the Team that owns toVault (toOwner); here the actor must own the
// source vault and toOwner (a team-<project> account) the destination, and an OAuth connection is refused.
func (a *Admin) copyVaultConnector(ctx context.Context, actor, fromVault, connectorID, toVault, toOwner string) (store.Connector, error) {
	if toVault == "" || toOwner == "" || toVault == fromVault {
		return store.Connector{}, errors.New("choose another vault to copy into")
	}
	// Only a Team's own account (team-<project>) or a server Crew's vault the actor owns (copying their own key into
	// their Crew) can be the destination, so a wrong or forged body can never copy a key into another person's vault.
	team := strings.HasPrefix(toOwner, "team-") && toOwner != actor
	crew := toOwner == actor && a.Store.IsCrewVault(toVault)
	// Nothing is copied out of a Crew vault: what was copied in (the owner's keys on first use) stays inside that Crew.
	if !team && !crew || a.Store.IsCrewVault(fromVault) {
		return store.Connector{}, errVaultCopyForbidden
	}
	if !a.Store.VaultConnectorOwnedBy(actor, fromVault, connectorID) || !a.Store.VaultOwnedBy(toOwner, toVault) {
		return store.Connector{}, errVaultCopyForbidden
	}
	src, ok := a.Store.GetConnector(connectorID)
	if !ok {
		return store.Connector{}, errors.New("unknown connector")
	}
	if src.OAuthServer != "" || src.OAuthCredentialID != "" {
		return store.Connector{}, errors.New("this connection uses a personal sign-in: each person signs in themselves")
	}
	if src.Transport == upstream.CommandTransport {
		return store.Connector{}, errors.New("this connection runs a program on its owner's Mac, so it cannot be shared with the Team")
	}
	// Bearer, Basic and custom headers keep their whole credential in the stored bytes plus the scheme, so they copy
	// completely. Anything else is refused with a reason instead of making a copy that fails when used.
	switch src.AuthScheme {
	case "", "Bearer", "Basic", "Headers":
	default:
		return store.Connector{}, errors.New("this connection's sign-in type cannot be shared with the Team yet")
	}
	var suffix [4]byte
	var c store.Connector
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if _, err = rand.Read(suffix[:]); err != nil {
			return store.Connector{}, err
		}
		c, err = a.addConnectorCustomFor(ctx, toVault, src.Provider, src.Label, "t"+hex.EncodeToString(suffix[:]), src.UpstreamURL, a.Store.ConnectorBearer(connectorID), src.AuthScheme, src.Transport)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			break
		}
	}
	if err != nil {
		return store.Connector{}, err
	}
	if err := a.Store.VaultAttachConnector(toOwner, toVault, c.ID); err != nil {
		_ = a.DeleteConnector(c.ID)
		return store.Connector{}, err
	}
	return c, nil
}
