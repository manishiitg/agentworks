package acpcli

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// Agents such as OpenCode and Antigravity (agy) ask multiple-choice questions
// as an elicitation form: a "qN" field with choices, plus an optional companion
// string field ("qN_custom" in OpenCode, "qN_other" in agy) for a typed answer.
// Shown as a generic form, each companion would become a second question; here
// each pair is one question whose typed answer fills the companion.
type questionForm struct {
	questions       []nativeinput.Question
	values          []map[string]string // per question: choice label -> const/enum value
	companionSuffix []string            // "", "_custom", or "_other"
}

type questionChoice struct {
	Const       string `json:"const"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type questionSchemaField struct {
	Type        string           `json:"type"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Enum        []string         `json:"enum"`
	EnumNames   []string         `json:"enumNames"`
	OneOf       []questionChoice `json:"oneOf"`
	AnyOf       json.RawMessage  `json:"anyOf"`
	Items       *struct {
		Type      string           `json:"type"`
		Enum      []string         `json:"enum"`
		EnumNames []string         `json:"enumNames"`
		OneOf     []questionChoice `json:"oneOf"`
		AnyOf     []questionChoice `json:"anyOf"`
	} `json:"items"`
}

var questionFieldID = regexp.MustCompile(`^q(\d+)$`)

func questionCompanion(id string, field questionSchemaField) (owner, suffix string, ok bool) {
	if field.Type != "string" && field.Type != "" {
		return "", "", false
	}
	if owner, cut := strings.CutSuffix(id, "_custom"); cut && questionFieldID.MatchString(owner) {
		if field.Description == "Type your own answer" || field.Description == "Add your own answer" {
			return owner, "_custom", true
		}
	}
	if owner, cut := strings.CutSuffix(id, "_other"); cut && questionFieldID.MatchString(owner) {
		if strings.HasPrefix(field.Description, "Optional free-form answer") || strings.EqualFold(strings.TrimSpace(field.Title), "Other") {
			return owner, "_other", true
		}
	}
	return "", "", false
}

func extractQuestionChoices(enum, enumNames []string, titled []questionChoice) ([]nativeinput.Option, map[string]string, bool) {
	options := make([]nativeinput.Option, 0, len(titled)+len(enum))
	values := map[string]string{}
	add := func(label, value, desc string) bool {
		label = strings.TrimSpace(label)
		if label == "" {
			label = strings.TrimSpace(value)
		}
		if label == "" {
			return false
		}
		if _, dup := values[label]; dup {
			label += " (" + value + ")"
		}
		values[label] = value
		options = append(options, nativeinput.Option{Label: label, Description: strings.TrimSpace(desc)})
		return true
	}
	if len(titled) > 0 {
		for _, choice := range titled {
			if strings.TrimSpace(choice.Title) == "" && strings.TrimSpace(choice.Const) == "" {
				return nil, nil, false
			}
			if !add(choice.Title, choice.Const, choice.Description) {
				return nil, nil, false
			}
		}
		return options, values, true
	}
	for i, v := range enum {
		name := ""
		if i < len(enumNames) {
			name = enumNames[i]
		}
		if !add(name, v, "") {
			return nil, nil, false
		}
	}
	return options, values, true
}

func parseQuestionForm(raw json.RawMessage) (questionForm, bool) {
	var schema struct {
		Properties map[string]questionSchemaField `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil || len(schema.Properties) == 0 {
		return questionForm{}, false
	}
	var ids []string
	companions := map[string]string{}
	for id, field := range schema.Properties {
		if questionFieldID.MatchString(id) {
			ids = append(ids, id)
			continue
		}
		owner, suffix, isCompanion := questionCompanion(id, field)
		if !isCompanion {
			return questionForm{}, false
		}
		if _, ownerExists := schema.Properties[owner]; !ownerExists {
			return questionForm{}, false
		}
		if _, dup := companions[owner]; dup {
			return questionForm{}, false
		}
		companions[owner] = suffix
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := strconv.Atoi(ids[i][1:])
		b, _ := strconv.Atoi(ids[j][1:])
		return a < b
	})
	var form questionForm
	choices := 0
	for _, id := range ids {
		field := schema.Properties[id]
		if strings.TrimSpace(field.Title) == "" {
			return questionForm{}, false
		}
		suffix := companions[id]
		text := strings.TrimSpace(field.Description)
		if text == "" {
			text = strings.TrimSpace(field.Title)
		}
		q := nativeinput.Question{ID: id, Header: strings.TrimSpace(field.Title), Question: text}
		var options []nativeinput.Option
		var values map[string]string
		var ok bool
		switch field.Type {
		case "string", "":
			if len(field.AnyOf) > 0 || field.Items != nil {
				return questionForm{}, false
			}
			if len(field.OneOf) > 0 && len(field.Enum) > 0 {
				return questionForm{}, false
			}
			options, values, ok = extractQuestionChoices(field.Enum, field.EnumNames, field.OneOf)
			if !ok {
				return questionForm{}, false
			}
		case "array":
			if field.Items == nil || len(field.Enum) > 0 || len(field.OneOf) > 0 || len(field.AnyOf) > 0 {
				return questionForm{}, false
			}
			titled := append([]questionChoice(nil), field.Items.OneOf...)
			titled = append(titled, field.Items.AnyOf...)
			options, values, ok = extractQuestionChoices(field.Items.Enum, field.Items.EnumNames, titled)
			if !ok || len(options) == 0 {
				return questionForm{}, false
			}
			q.MultiSelect = true
		default:
			return questionForm{}, false
		}
		q.Options = options
		if len(q.Options) > 0 {
			choices++
		}
		q.AllowOther = suffix != "" || len(q.Options) == 0
		form.questions = append(form.questions, q)
		form.values = append(form.values, values)
		form.companionSuffix = append(form.companionSuffix, suffix)
	}
	return form, choices > 0
}

func (f questionForm) ask(ctx context.Context, provider, agent string) nativeinput.FormResult {
	answers, err := nativeinput.AskWithKind(ctx, nativeinput.FormRequest, f.questions)
	if err != nil {
		log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=cancel reason=not_answered", provider, agent, len(f.questions))
		return nativeinput.FormResult{Action: "cancel"}
	}
	content := map[string]any{}
	for i, q := range f.questions {
		a := answers[i]
		trimmedOther := strings.TrimSpace(a.OtherText)
		if q.MultiSelect {
			if len(a.SelectedLabels) == 0 && trimmedOther == "" {
				log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=cancel reason=invalid_answer field=%s", provider, agent, len(f.questions), q.ID)
				return nativeinput.FormResult{Action: "cancel"}
			}
			if len(a.SelectedLabels) > 0 {
				picked := make([]string, 0, len(a.SelectedLabels))
				for _, label := range a.SelectedLabels {
					val, ok := f.values[i][label]
					if !ok {
						log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=cancel reason=invalid_answer field=%s", provider, agent, len(f.questions), q.ID)
						return nativeinput.FormResult{Action: "cancel"}
					}
					picked = append(picked, val)
				}
				content[q.ID] = picked
			}
			if trimmedOther != "" {
				if suffix := f.companionSuffix[i]; suffix != "" {
					content[q.ID+suffix] = trimmedOther
				} else {
					existing, _ := content[q.ID].([]string)
					content[q.ID] = append(existing, trimmedOther)
				}
			}
			continue
		}
		switch {
		case len(a.SelectedLabels) == 1 && trimmedOther == "":
			val, ok := f.values[i][a.SelectedLabels[0]]
			if !ok {
				log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=cancel reason=invalid_answer field=%s", provider, agent, len(f.questions), q.ID)
				return nativeinput.FormResult{Action: "cancel"}
			}
			content[q.ID] = val
		case len(a.SelectedLabels) == 0 && trimmedOther != "":
			if suffix := f.companionSuffix[i]; suffix != "" {
				content[q.ID+suffix] = trimmedOther
			} else {
				content[q.ID] = trimmedOther
			}
		default:
			log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=cancel reason=invalid_answer field=%s", provider, agent, len(f.questions), q.ID)
			return nativeinput.FormResult{Action: "cancel"}
		}
	}
	log.Printf("[NATIVE_FORM] provider=%s agent=%s questions=%d action=accept", provider, agent, len(f.questions))
	return nativeinput.FormResult{Action: "accept", Content: content}
}
