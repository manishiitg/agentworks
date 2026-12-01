package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestEventRegistryValid(t *testing.T) {
	if err := validateEventRegistry(); err != nil {
		t.Fatalf("validateEventRegistry failed: %v", err)
	}
}

// TestGeneratedAPISchemasMatch ensures committed agent_go/schemas/*.schema.json
// files for pkg/apicontract stay byte-for-byte identical to cmd/schema-gen.
func TestGeneratedAPISchemasMatch(t *testing.T) {
	tmpDir := t.TempDir()
	if err := generateAPISchemas(tmpDir); err != nil {
		t.Fatalf("generateAPISchemas failed: %v", err)
	}
	committedDir := filepath.Join("..", "..", "schemas")
	for _, target := range apiSchemaTargets() {
		t.Run(target.name, func(t *testing.T) {
			generatedPath := filepath.Join(tmpDir, target.name)
			committedPath := filepath.Join(committedDir, target.name)

			generated, err := os.ReadFile(generatedPath)
			if err != nil {
				t.Fatalf("read generated %s: %v", target.name, err)
			}
			committed, err := os.ReadFile(committedPath)
			if err != nil {
				t.Fatalf("missing committed schema %s (run `cd agent_go && GOWORK=off go run ./cmd/schema-gen`): %v\n--- GENERATED %s ---\n%s--- END ---", committedPath, err, target.name, string(generated))
			}
			if !bytes.Equal(committed, generated) {
				t.Fatalf("API schema drift detected in agent_go/schemas/%s (run `cd agent_go && GOWORK=off go run ./cmd/schema-gen && cd ../frontend && npm run types:generate`)\ncommitted=%d bytes, generated=%d bytes\n--- GENERATED %s ---\n%s--- END ---", target.name, len(committed), len(generated), target.name, string(generated))
			}
		})
	}
}
