package apicontract

import "github.com/invopop/jsonschema"

// LongFileNoticeKind is which kind of project file grew past its recommended size.
type LongFileNoticeKind string

const (
	LongFileNoticeKindRules      LongFileNoticeKind = "rules"
	LongFileNoticeKindRulesTotal LongFileNoticeKind = "rules_total"
	LongFileNoticeKindMemory     LongFileNoticeKind = "memory"
	LongFileNoticeKindSkill      LongFileNoticeKind = "skill"
)

// AllLongFileNoticeKinds returns every valid LongFileNoticeKind in deterministic order.
func AllLongFileNoticeKinds() []LongFileNoticeKind {
	return []LongFileNoticeKind{
		LongFileNoticeKindRules,
		LongFileNoticeKindRulesTotal,
		LongFileNoticeKindMemory,
		LongFileNoticeKindSkill,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (LongFileNoticeKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllLongFileNoticeKinds()))
	for _, v := range AllLongFileNoticeKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "LongFileNoticeKind",
		Type:  "string",
		Enum:  values,
	}
}

// LongFileNotice is one project file past its recommended size, with the request the agent gets to tidy it.
type LongFileNotice struct {
	ID       string             `json:"id"`
	Kind     LongFileNoticeKind `json:"kind"`
	Path     string             `json:"path"`
	Title    string             `json:"title"`
	Detail   string             `json:"detail"`
	Request  string             `json:"request"`
	Lines    int                `json:"lines"`
	Bytes    int64              `json:"bytes"`
	MaxLines int                `json:"max_lines,omitempty"`
	MaxBytes int64              `json:"max_bytes,omitempty"`
}

// LongFileNoticesRequest is POST /api/project-files/long-notices. Dismiss ("Not now") hides one notice until the
// file grows; Asked (Tidy up) hides it in every chat while one agent works on it.
type LongFileNoticesRequest struct {
	WorkspacePath string `json:"workspace_path"`
	Dismiss       string `json:"dismiss,omitempty"`
	Asked         string `json:"asked,omitempty"`
}

// LongFileNoticesResponse is the notices to show in this project's chats.
type LongFileNoticesResponse struct {
	Notices []LongFileNotice `json:"notices"`
}

// LongFileNoticesSchema is the schema-gen root for the long-file notices wire contract.
type LongFileNoticesSchema struct {
	Request  LongFileNoticesRequest  `json:"request"`
	Response LongFileNoticesResponse `json:"response"`
}
