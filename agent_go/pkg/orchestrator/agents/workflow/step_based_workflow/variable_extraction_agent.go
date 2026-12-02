package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
)

// Variable represents a single variable definition
type Variable struct {
	Name        string                 `json:"name"`        // e.g., "AWS_ACCOUNT_ID"
	Value       string                 `json:"value"`       // Workflow default; an explicit empty string is a value.
	Description string                 `json:"description"` // e.g., "AWS account number for deployment"
	Type        string                 `json:"type,omitempty"`
	Required    bool                   `json:"required,omitempty"`
	Schema      map[string]interface{} `json:"schema,omitempty"` // Optional nested constraints, owned by this input.
}

// VariableGroup stores an optional named set of sparse input overrides.
type VariableGroup struct {
	Name   string            `json:"name"`   // Unique identifier and display label (e.g., "Production", "Staging")
	Values map[string]string `json:"values"` // Variable name -> value mapping
}

// VariablesManifest contains all extracted variables
// Defaults and optional saved values share one invocation schema.
type VariablesManifest struct {
	Variables      []Variable      `json:"variables"`        // List of variable definitions
	Groups         []VariableGroup `json:"groups,omitempty"` // Optional saved sets of input overrides; storage key is unchanged.
	ExtractionDate string          `json:"extraction_date"`
}

// variablesFileMutex ensures thread-safe access to variables.json
var variablesFileMutex sync.Mutex

// readVariablesFromFile reads variables.json from the workspace using BaseOrchestrator's ReadWorkspaceFile
func readVariablesFromFile(ctx context.Context, workspacePath string, readFile func(context.Context, string) (string, error)) (*VariablesManifest, error) {
	variablesPath := filepath.Join("variables", "variables.json")

	variablesFileMutex.Lock()
	defer variablesFileMutex.Unlock()

	content, err := readFile(ctx, variablesPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read variables.json: %w", err)
	}

	var manifest VariablesManifest
	if err := json.Unmarshal([]byte(content), &manifest); err != nil {
		return nil, fmt.Errorf("failed to parse variables.json: %w", err)
	}
	for _, group := range manifest.Groups {
		if err := ValidateInputSetName(group.Name); err != nil {
			return nil, err
		}
	}

	return &manifest, nil
}
