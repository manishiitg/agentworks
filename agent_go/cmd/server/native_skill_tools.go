package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
)

type nativeSkillRegistrar interface {
	RegisterCustomTool(string, string, map[string]interface{}, func(context.Context, map[string]interface{}) (string, error), string) error
}

// The existing Skills tool gets the same project discovery, preview/import and
// invocation inventory as the screen. The captured project root is not input;
// every call still crosses the HTTP handlers' current owner/token/file checks.
func (api *StreamingAPI) registerNativeSkillTools(reg nativeSkillRegistrar, disabled func(string) bool, product, projectSkillsDir string) error {
	if product != "work" || projectSkillsDir == "" {
		return nil
	}
	root := strings.TrimSuffix(projectSkillsDir, "/skills")
	for _, operation := range []struct {
		name, description string
		write, invocation bool
	}{
		{"discover_native_skills", "Discover native skills for this own project without copying. Pass provider; optional id previews its instructions and source. Only server-admitted sources are read.", false, false},
		{"import_native_skill", "Explicitly copy one id returned by native_discover into this project's existing skills folder. Originals stay unchanged; does not select or execute it.", true, false},
		{"set_plugin_shortcut", "Save a personal default for one shortcut in this project only when explicitly asked. Pass provider, shortcut without slash and exact choice id from list_invocable_skills, or empty id to forget. Does not send.", true, true},
		{"list_invocable_skills", "List this exact current chat's prepared native skills for explicit invocation. Pass provider only; the current chat is bound automatically; requested is not proof executed. Unsupported programs say so.", false, true},
	} {
		if disabled != nil && disabled(operation.name) {
			continue
		}
		properties := map[string]interface{}{"provider": map[string]any{"type": "string", "description": "Selected program, for example claude-code or codex-cli. Use plugins to discover local skill packages or import a confirmed package id in its listed scope."}}
		required := []string{"provider"}
		// session_id is reserved for routing and stripped before tool validation.
		if operation.invocation && operation.write {
			properties["shortcut"] = map[string]any{"type": "string"}
			properties["id"] = map[string]any{"type": "string"}
			required = append(required, "shortcut", "id")
		} else if !operation.invocation {
			properties["id"] = map[string]any{"type": "string", "description": "Opaque source ID from native_discover; omit to list."}
			if operation.write {
				required = append(required, "id")
			}
		}
		err := reg.RegisterCustomTool(operation.name, operation.description, map[string]any{"type": "object", "properties": properties, "required": required}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://internal.invalid", nil)
			if err != nil {
				return "", err
			}
			if externalArg(args, "provider") == "plugins" && !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), mySkillsPerson(ctx)) {
				return "", fmt.Errorf("Use your own desktop chat for plugin discovery.")
			}
			query := url.Values{"workspace_path": {root}, "provider": {externalArg(args, "provider")}}
			handler := api.nativeSkillsRoute(operation.write)
			method, endpoint := http.MethodGet, "/api/skills/discover"
			var body any
			if operation.invocation {
				session := chatSessionIDFromContext(ctx)
				if session == "" {
					log.Printf("[SKILLS] event=native_inventory project=%s reason=missing_chat_session", root)
					return "", fmt.Errorf("Open this project chat to list its native skills.")
				}
				query.Set("session_id", session)
				log.Printf("[SKILLS] event=native_inventory project=%s session=%s provider=%q source=context", root, session, query.Get("provider"))
				handler = api.ownNativeSkillRoute(false, api.nativeSkillCatalogHandler)
				endpoint = "/api/skills/invocation"
				if operation.write {
					if !isOwnerOriginatedTurn(session, mySkillsPerson(ctx)) {
						return "", fmt.Errorf("Choose a shortcut from your own project chat.")
					}
					method = http.MethodPut
					handler = api.ownNativeSkillRoute(true, api.saveShortcutHandler)
					body = map[string]string{"shortcut": externalArg(args, "shortcut"), "id": externalArg(args, "id")}
				}
			} else if operation.write {
				method = http.MethodPost
				body = map[string]string{"id": externalArg(args, "id")}
			} else {
				query.Set("id", externalArg(args, "id"))
			}
			status, response := scheduleHandler(r, handler, method, endpoint, nil, query, body)
			if status >= 400 {
				return "", fmt.Errorf("%s", strings.TrimSpace(string(response)))
			}
			return string(response), nil
		}, "skill_tools")
		if err != nil {
			return err
		}
	}
	return nil
}
