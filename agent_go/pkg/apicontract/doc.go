// Package apicontract holds canonical Go wire types shared between the HTTP/SSE
// backend (agent_go/cmd/server, agent_go/internal/*) and the TypeScript frontend
// (via agent_go/cmd/schema-gen -> agent_go/schemas/*.schema.json ->
// frontend/scripts/generate-event-types.mjs -> frontend/src/generated/*.ts).
//
// Rules for types in this package:
//   - Wire DTOs and string enums only (no HTTP handlers or business logic).
//   - Non-omitempty fields become required in JSON Schema and TypeScript;
//     omitempty fields become optional.
//   - Client-only UI fields (selected, tabId, online_project, actions, etc.)
//     never belong here — keep them in frontend wrapper types.
//   - After editing any type here, regenerate schemas and TypeScript types
//     (go run ./cmd/schema-gen && cd ../frontend && npm run types:generate).
//     Drift is enforced by `go test ./cmd/schema-gen`,
//     `vitest src/generated/schemaDrift.test.ts`, and `scripts/check-schema-drift.sh`.
package apicontract
