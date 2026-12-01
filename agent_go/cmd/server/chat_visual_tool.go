package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/chatvisuals"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

const (
	chatVisualToolName = "author_chat_visual"
	// Matches frontend/src/pages/chatVisualImageLink.ts.
	chatVisualImagePath        = "/render/chat-visual"
	chatVisualImageMaxFragment = 96000
)

// registerChatVisualTool adds the visual tool. appURL is the address people
// open this app at; the image page lives there (#4984). userID is the person
// chatting: the image keeps their light or dark look and colours.
func registerChatVisualTool(reg definitionToolRegistrar, appURL func() string, userID string) error {
	schema, err := chatvisuals.AuthorSchema()
	if err != nil {
		return err
	}
	// The generated schema holds exactly one visual; image_link rides alongside it.
	schema["properties"].(map[string]any)["image_link"] = map[string]any{
		"type":        "boolean",
		"description": "Also return a link to a page showing only this visual, to screenshot as a PNG (read chat-visuals: Save or send as an image).",
	}
	schema["maxProperties"] = 2
	return reg.RegisterCustomTool(chatVisualToolName,
		"Turn supplied data into one ready-to-paste chat visual. Use proactively when explaining a concept, multi-step flow, architecture, or implementation. Provide exactly one of diagram (groups, node badge/code cues, and solid/dashed/error/success edges), compare (Before/After or side-by-side options), schema (data model / ER entities and relations), chart, timeline or cards, or use sequence for calls and replies or swimlane for ordered steps by role. On success copy the entire returned chat-ui block unchanged into your reply with the main facts in prose. If the fields cannot be corrected, give the prose answer. Set image_link to also get a page to screenshot when the person wants the visual as an image file.",
		schema, func(ctx context.Context, args map[string]any) (string, error) {
			imageLink, _ := args["image_link"].(bool)
			fields := make(map[string]any, len(args))
			for key, value := range args {
				if key != "image_link" {
					fields[key] = value
				}
			}
			block, err := chatvisuals.Author(ctx, fields)
			if err != nil || !imageLink {
				return block, err
			}
			link, err := chatVisualImageLink(appURL(), fields, chatVisualLook(ctx, userID))
			if err != nil {
				return "", err
			}
			var out strings.Builder
			encoder := json.NewEncoder(&out)
			encoder.SetEscapeHTML(false)
			err = encoder.Encode(map[string]string{
				"chat_block": block,
				"image_page": link,
				"save_image": "Open image_page with your browser tool, wait for the selector html[data-chat-visual-ready=true], then take a screenshot to outputs/visuals/<name>.png under the project folder your browser tool may write to. Paste chat_block in your reply only if the visual should also appear in the chat.",
			})
			return strings.TrimSpace(out.String()), err
		}, "presentation")
}

// chatVisualLook is the person's current mode, colours, borders and fonts, so the
// picture looks like their chat. Custom CSS and backgrounds stay out of the link.
func chatVisualLook(ctx context.Context, userID string) appearanceTheme {
	current := defaultAppearanceTheme()
	if userID != "" {
		path := filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(userID, "preferences"), "appearance.json"))
		var doc appearanceDocument
		if raw, exists, err := readFileFromWorkspace(ctx, path); err == nil && exists && json.Unmarshal([]byte(raw), &doc) == nil && doc.Current.Mode != "" {
			current = doc.Current
		}
	}
	return appearanceTheme{
		Name: current.Name, Mode: current.Mode,
		InterfaceFont: current.InterfaceFont, CodeFont: current.CodeFont,
		InterfaceSize: current.InterfaceSize, CodeSize: current.CodeSize,
		Colors:  map[string]map[string]string{current.Mode: current.Colors[current.Mode]},
		Borders: current.Borders,
	}
}

// chatVisualImageLink puts the validated visual and the look in the URL fragment,
// which browsers never send to the server: the page needs no sign-in and reads nothing.
func chatVisualImageLink(appURL string, fields map[string]any, look appearanceTheme) (string, error) {
	data, err := json.Marshal(struct {
		Visual map[string]any  `json:"visual"`
		Theme  appearanceTheme `json:"theme"`
	}{fields, look})
	if err != nil {
		return "", errors.New("visual input could not be read")
	}
	fragment := base64.RawURLEncoding.EncodeToString(data)
	if len(fragment) > chatVisualImageMaxFragment {
		return "", errors.New("the visual is too long for an image link. Use fewer items or shorter text")
	}
	return strings.TrimRight(appURL, "/") + chatVisualImagePath + "#" + fragment, nil
}
