package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/chatvisuals"
)

const (
	chatVisualToolName = "author_chat_visual"
	// Matches frontend/src/pages/chatVisualImageLink.ts.
	chatVisualImagePath        = "/render/chat-visual"
	chatVisualImageMaxFragment = 96000
)

// registerChatVisualTool adds the visual tool. appURL is the address people
// open this app at; the image page lives there (#4984).
func registerChatVisualTool(reg definitionToolRegistrar, appURL func() string) error {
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
		"Turn supplied data into one ready-to-paste chat visual. Provide exactly one of diagram, chart, timeline or cards, or use sequence for calls and replies or swimlane for ordered steps by role. On success copy the entire returned chat-ui block unchanged into your reply with the main facts in prose. If the fields cannot be corrected, give the prose answer. Set image_link to also get a page to screenshot when the person wants the visual as an image file.",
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
			link, err := chatVisualImageLink(appURL(), fields)
			if err != nil {
				return "", err
			}
			var out strings.Builder
			encoder := json.NewEncoder(&out)
			encoder.SetEscapeHTML(false)
			err = encoder.Encode(map[string]string{
				"chat_block": block,
				"image_page": link,
				"save_image": "Open image_page with your browser tool, wait for the selector html[data-chat-visual-ready=true], then take a full-page screenshot to outputs/visuals/<name>.png under the project folder your browser tool may write to. Paste chat_block in your reply only if the visual should also appear in the chat.",
			})
			return strings.TrimSpace(out.String()), err
		}, "presentation")
}

// chatVisualImageLink puts the validated visual in the URL fragment, which
// browsers never send to the server: the page needs no sign-in and reads nothing.
func chatVisualImageLink(appURL string, fields map[string]any) (string, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return "", errors.New("visual input could not be read")
	}
	fragment := base64.RawURLEncoding.EncodeToString(data)
	if len(fragment) > chatVisualImageMaxFragment {
		return "", errors.New("the visual is too long for an image link. Use fewer items or shorter text")
	}
	return strings.TrimRight(appURL, "/") + chatVisualImagePath + "#" + fragment, nil
}
