package apicontract

import "time"

// KnowledgeBootstrap is returned by GET /api/knowledgebase/bootstrap.
type KnowledgeBootstrap struct {
	OrganizationID   string `json:"organization_id"`
	ProfileID        string `json:"profile_id"`
	ChatWorkspace    string `json:"chat_workspace"`
	IsAdmin          bool   `json:"is_admin"`
	IdentityID       string `json:"identity_id"`
	CanWrite         bool   `json:"can_write"`
	BackupConfigured bool   `json:"backup_configured"`
	GitMissing       string `json:"git_missing"`
}

// KnowledgeProject is returned by GET /api/knowledgebase/project: how a project uses Brain.
type KnowledgeProject struct {
	ManifestVersion string `json:"manifest_version"`
	BrainAccess     string `json:"brain_access" jsonschema:"enum=off,enum=read,enum=write"`
	CanManage       bool   `json:"can_manage"`
}

// KnowledgeAccessProposal is one pending Brain access change waiting for its owner's confirmation.
type KnowledgeAccessProposal struct {
	ID        string         `json:"id"`
	Owner     string         `json:"owner"`
	Arguments map[string]any `json:"arguments"`
	ExpiresAt time.Time      `json:"expires_at"`
}

// KnowledgeAccessProposalsResponse is returned by GET /api/knowledgebase/access-proposals.
type KnowledgeAccessProposalsResponse struct {
	Proposals []KnowledgeAccessProposal `json:"proposals"`
}

// KnowledgeAccessDecisionRequest is the body of POST /api/knowledgebase/access-proposals.
type KnowledgeAccessDecisionRequest struct {
	ID      string  `json:"id"`
	Approve bool    `json:"approve"`
	PAT     *string `json:"pat,omitempty"`
}

// KnowledgebaseSchema is the root schema container exported to knowledgebase.schema.json.
type KnowledgebaseSchema struct {
	AccessDecisionRequest   KnowledgeAccessDecisionRequest   `json:"access_decision_request"`
	AccessProposal          KnowledgeAccessProposal          `json:"access_proposal"`
	AccessProposalsResponse KnowledgeAccessProposalsResponse `json:"access_proposals_response"`
	Bootstrap               KnowledgeBootstrap               `json:"bootstrap"`
	Project                 KnowledgeProject                 `json:"project"`
}
