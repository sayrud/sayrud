package routeutil

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"
)

// Limits of the url values, in characters.
const (
	maxURLLength      = 2048
	maxURLTitleLength = 500
)

var (
	// urlPattern only allows web addresses, as the values become the links of the web app. It is the same as the frontend utils/links.ts.
	urlPattern = regexp.MustCompile(`^(?i:https?)://[^\s/?#]+\S*$`)
	// markdownLinkPattern matches a single Markdown link, the text form of a url value with a title.
	markdownLinkPattern = regexp.MustCompile(`^\[(.*)\]\((\S+)\)$`)
)

// NewURLValue returns the stored value of a url field, or nil if the address is empty. The title is optional.
func NewURLValue(address, title string) interface{} {
	address, title = strings.TrimSpace(address), strings.Join(strings.Fields(title), " ")
	if address == "" {
		return nil
	}
	value := map[string]interface{}{"url": address}
	if title != "" {
		value["title"] = title
	}
	return value
}

// URLAddress returns the address of a url value, empty if it is not one.
func URLAddress(value interface{}) string {
	v, _ := value.(map[string]interface{})
	address, _ := v["url"].(string)
	return address
}

// URLTitle returns the title of a url value, empty if it has none.
func URLTitle(value interface{}) string {
	v, _ := value.(map[string]interface{})
	title, _ := v["title"].(string)
	return title
}

// URLText returns the text form of a url value: the address, or a Markdown link if it has a title. ParseURL reads it back.
func URLText(value interface{}) string {
	address, title := URLAddress(value), URLTitle(value)
	if address == "" || title == "" {
		return address
	}
	return "[" + title + "](" + address + ")"
}

// ParseURL parses the text as a url value: an address, one without a scheme starting with www., or a Markdown link.
// It returns nil for the other texts.
func ParseURL(text string) interface{} {
	text = strings.TrimSpace(text)
	address, title := text, ""
	if m := markdownLinkPattern.FindStringSubmatch(text); m != nil {
		title, address = m[1], m[2]
	}
	if len(address) > 4 && strings.EqualFold(address[:4], "www.") {
		address = "https://" + address
	}
	value := NewURLValue(address, title)
	if value == nil || !checkURLValue(value) {
		return nil
	}
	return value
}

// NormalizeURL converts the forms the API accepts besides the stored one: the texts of ParseURL, and an object with an empty title or address.
// The other values are returned as is, to be rejected by CheckValue.
func NormalizeURL(value interface{}) interface{} {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		if parsed := ParseURL(v); parsed != nil {
			return parsed
		}
	case map[string]interface{}:
		address, ok := v["url"].(string)
		title, hasTitle := v["title"].(string)
		if !ok || (!hasTitle && v["title"] != nil) || len(lo.OmitByKeys(v, []string{"url", "title"})) > 0 {
			return value
		}
		return NewURLValue(address, title)
	}
	return value
}

// checkURLValue reports whether the value is a stored url value: a web address and an optional title of a single line.
func checkURLValue(value interface{}) bool {
	v, ok := value.(map[string]interface{})
	if !ok {
		return false
	}
	address, ok := v["url"].(string)
	if !ok || !urlPattern.MatchString(address) || utf8.RuneCountInString(address) > maxURLLength {
		return false
	}
	raw, hasTitle := v["title"]
	title, ok := raw.(string)
	if hasTitle && (!ok || title == "" || strings.ContainsAny(title, "\r\n") || utf8.RuneCountInString(title) > maxURLTitleLength) {
		return false
	}
	return len(v) == 1 || (len(v) == 2 && hasTitle)
}
