package api

import (
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"aiseed.ai/aiseed/internal/server/aihelper"
)

// aiConfigNameMaxRunes bounds the display name of an AI service, in characters,
// on create and on edit alike.
const aiConfigNameMaxRunes = 64

// validateAIConfigName is the one bound both a create and an edit apply to a
// service name, so that a name the API accepts is a name the API can later
// change. When the two disagreed - create accepted up to deployment.MaxNameRunes (256) and
// edit held 64 - the API could store a 70-character name and then refuse every
// edit of that service, because the edit dialog always sends the name back and
// the edit path re-validated it: the row was permanently uneditable through the
// console, which is how the defect was filed.
//
// stored is the name the row already holds, and is "" on a create. A patch that
// sends the stored name back unchanged skips the bound: rows created by a build
// with the wider limit are already in databases in the field, and refusing their
// name would leave the operator unable to fix anything else about that service
// without inventing a new name for it first. A name the operator is changing now
// is held to the bound, because that is a value they are writing and can see the
// rule for.
func validateAIConfigName(w http.ResponseWriter, value, stored string) bool {
	if !utf8.ValidString(value) || containsControl(value) {
		writeFieldInvalid(w, "name", "must contain valid text without control characters")
		return false
	}
	if value == stored {
		return true
	}
	if utf8.RuneCountInString(value) > aiConfigNameMaxRunes {
		writeFieldInvalid(w, "name", "must be at most "+strconv.Itoa(aiConfigNameMaxRunes)+" characters")
		return false
	}
	return true
}

// validateAIColumn bounds one stored text field of an AI service by its
// character limit.
//
// The count is characters, and the message says so: the same function once
// compared len(value), which is bytes, while telling the operator the limit was
// in characters. Those differ for every name written in Chinese, and the
// disagreement was invisible until a value was long enough that the byte count
// crossed a limit the character count had not reached. The SQLite store keeps
// these columns as TEXT, which has no enforced width, so the character count is
// also the bound the schema can honestly claim; where a column width does matter
// it is the store's to enforce on write, not a message to mis-state here.
func validateAIColumn(w http.ResponseWriter, field, value string, maximum int) bool {
	if !utf8.ValidString(value) || containsControl(value) {
		writeFieldInvalid(w, field, "must contain valid text without control characters")
		return false
	}
	if utf8.RuneCountInString(value) > maximum {
		writeFieldInvalid(w, field, "must be at most "+strconv.Itoa(maximum)+" characters")
		return false
	}
	return true
}

// validateAIBaseURL normalizes an endpoint address and rejects one the client
// could not call. The platform stores base addresses, so a pasted call path is
// dropped (aihelper.NormalizeBaseURL); what remains must be an absolute
// http(s) address with a host.
//
// required is true where a missing address is the caller's error: an edit and
// a connection test both name the address they mean. A create may omit it - a
// preset fills it in, and a service stored without one is only a configuration
// the assistant reports as unusable.
func validateAIBaseURL(w http.ResponseWriter, raw string, required bool) (string, bool) {
	base, _ := aihelper.NormalizeBaseURL(raw)
	if base == "" {
		if !required {
			return "", true
		}
		writeFieldInvalid(w, "base_url", "is required")
		return "", false
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeFieldInvalid(w, "base_url", "must be an http or https address such as https://api.deepseek.com/v1")
		return "", false
	}
	if !validateAIColumn(w, "base_url", base, 255) {
		return "", false
	}
	return base, true
}
