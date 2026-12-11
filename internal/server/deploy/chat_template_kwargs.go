package deploy

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"aiseed.ai/aiseed/internal/server/messages"
)

const (
	ChatTemplateKwargsKey   = "default_chat_template_kwargs"
	ChatTemplateKwargsFlag  = "--default-chat-template-kwargs"
	paramChatTemplateKwargs = ChatTemplateKwargsKey
	chatTemplateKwargsFlag  = ChatTemplateKwargsFlag
)

func chatTemplateCommand(engine string, command EffectiveCommand) bool {
	if command.Mode != CommandEngine {
		return false
	}
	switch engine {
	case EngineVLLM, EngineSGLang:
		return len(command.Entrypoint) == 0 || isEngineServerCommand(engine, command.Entrypoint)
	default:
		return false
	}
}

// ArgsWithoutChatTemplate keeps the other user arguments when an edit moves
// a recognized chat-template option to its own field.
func ArgsWithoutChatTemplate(engine string, args []string) []string {
	other, _ := splitChatTemplateArgs(engine, args)
	return other
}

// WithChatTemplateArg exposes the saved value when the author has not already
// supplied a chat-template option in the argument text.
func WithChatTemplateArg(engine string, args []string, value string) []string {
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	if residualChatTemplateFlag(engine, args[:end]) != "" {
		return args
	}
	return slices.Insert(slices.Clone(args), end, ChatTemplateKwargsFlag, value)
}

func chatTemplateObject(value any) (map[string]any, bool) {
	var raw []byte
	if text, ok := value.(string); ok {
		raw = []byte(text)
	} else {
		var err error
		raw, err = json.Marshal(value)
		if err != nil {
			return nil, false
		}
	}
	if !json.Valid(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	err := decoder.Decode(&object)
	return object, err == nil && object != nil
}

func chatTemplateObjectError() error {
	return messages.NewProductError(ErrorQuickParamJSONObject, "Chat template kwargs must be a JSON object",
		map[string]any{"key": paramChatTemplateKwargs})
}

// normalizeVLLMChatTemplateArgs folds the dotted options as one unit. vLLM
// appends the merged dotted object after all whole-object options, so it
// replaces them even when the dotted option originally came first.
func normalizeVLLMChatTemplateArgs(args []string, expandVariables bool) (normalized []string, opaque bool) {
	prefix := chatTemplateKwargsFlag + "."
	if !hasDottedChatTemplateArgs(args) {
		return args, false
	}
	merged := map[string]any{}
	out := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "--" {
			return args, true
		}
		flag, value, inline := splitInlineFlag(token)
		isDotted := strings.HasPrefix(flag, prefix)
		if flag != chatTemplateKwargsFlag && !isDotted {
			out = append(out, token)
			continue
		}
		if !inline {
			if index+1 == len(args) || strings.HasPrefix(args[index+1], "--") {
				return args, true
			}
			index++
			value = args[index]
		}
		if expandVariables && strings.Contains(value, "${") {
			return args, true
		}
		if !isDotted {
			if _, ok := chatTemplateObject(unquoteArgument(value)); !ok {
				return args, true
			}
			continue
		}
		update, ok := dottedChatTemplateObject(strings.TrimPrefix(flag, prefix), value)
		if !ok {
			return args, true
		}
		mergeDottedChatTemplateObject(merged, update)
	}
	return append(out, chatTemplateKwargsFlag, jsonText(merged)), false
}

func hasDottedChatTemplateArgs(args []string) bool {
	for _, token := range args {
		if strings.HasPrefix(token, chatTemplateKwargsFlag+".") {
			return true
		}
	}
	return false
}

func residualChatTemplateFlag(engine string, args []string) string {
	for _, token := range args {
		flag, _, _ := splitInlineFlag(token)
		if isChatTemplateFlag(engine, flag) {
			return flag
		}
	}
	return ""
}

func isChatTemplateFlag(engine, flag string) bool {
	return flag == chatTemplateKwargsFlag || (engine == EngineVLLM && strings.HasPrefix(flag, chatTemplateKwargsFlag+"."))
}

// EditPreviewChatTemplateArgs reads chat-template flags from the saved snapshot,
// which may keep opaque values, and keeps the other catalog arguments.
func EditPreviewChatTemplateArgs(engine string, catalog, snapshot []string) []string {
	if engine != EngineVLLM && engine != EngineSGLang {
		return catalog
	}
	other, _ := splitChatTemplateArgs(engine, catalog)
	_, chat := splitChatTemplateArgs(engine, snapshot)
	return append(chat, other...)
}

// EditChatTemplateSnapshot removes arguments already handled by Materialize,
// including a template value discarded by an explicit unset. An empty result
// means the snapshot needs no update.
func (m Materialized) EditChatTemplateSnapshot(engine string, snapshot CatalogSelection) ([]byte, error) {
	if _, consumed := m.TemplateParams[paramChatTemplateKwargs]; !consumed {
		return nil, nil
	}
	other, chat := splitChatTemplateArgs(engine, snapshot.ExtraArgs)
	if len(chat) == 0 {
		return nil, nil
	}
	if err := snapshot.SetTemplateArgs(other); err != nil {
		return nil, err
	}
	return snapshot.Encode()
}

func splitChatTemplateArgs(engine string, args []string) (other, chat []string) {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			return append(other, args[index:]...), chat
		}
		flag, _, inline := splitInlineFlag(arg)
		if !isChatTemplateFlag(engine, flag) {
			other = append(other, arg)
			continue
		}
		chat = append(chat, arg)
		if !inline && index+1 < len(args) {
			value := args[index+1]
			dotted := flag != chatTemplateKwargsFlag
			if !strings.HasPrefix(value, "-") || looksLikeNegativeNumber(value) || (dotted && !strings.HasPrefix(value, "--")) {
				index++
				chat = append(chat, value)
			}
		}
	}
	return other, chat
}

func opaqueChatTemplateConflict(flag, source string, value any) error {
	return messages.NewProductError(ErrorLaunchConfigConflict,
		"Chat template parameters conflict with "+flag+" in "+source,
		map[string]any{"key": paramChatTemplateKwargs, "flag": flag, "field_value": value, "source": source, "reason": "raw_chat_template_arg"})
}

// Keep values that might use vLLM's numeric-suffix extensions or Python's
// non-finite numbers in argv. JSON values keep their type and number spelling.
var vllmExtendedChatTemplateValue = regexp.MustCompile(`(?i)^[+-]?(?:[0-9.].*|inf(?:inity)?|nan)$`)

func dottedChatTemplateObject(path, raw string) (map[string]any, bool) {
	var value any
	switch {
	case strings.HasSuffix(path, "+"):
		path = strings.TrimSuffix(path, "+")
		parts := strings.Split(raw, ",")
		values := make([]any, len(parts))
		for index, part := range parts {
			values[index] = part
		}
		value = values
	case json.Valid([]byte(raw)):
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&value) != nil {
			return nil, false
		}
	case vllmExtendedChatTemplateValue.MatchString(strings.TrimSpace(raw)):
		return nil, false
	default:
		value = raw
	}
	keys := strings.Split(path, ".")
	for index := len(keys) - 1; index >= 0; index-- {
		if keys[index] == "" || strings.Contains(keys[index], "+") {
			return nil, false
		}
		value = map[string]any{keys[index]: value}
	}
	return value.(map[string]any), true
}

func mergeDottedChatTemplateObject(dst, src map[string]any) {
	for key, next := range src {
		switch value := next.(type) {
		case map[string]any:
			if existing, ok := dst[key].(map[string]any); ok {
				mergeDottedChatTemplateObject(existing, value)
				continue
			}
		case []any:
			if existing, ok := dst[key].([]any); ok {
				next = append(existing, value...)
			}
		}
		dst[key] = next
	}
}
