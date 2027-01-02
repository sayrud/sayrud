package routeutil

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/db"
)

// ValueText returns the display text of the value, the same as valueToText of the frontend. boolText returns the text of the checkbox values.
func ValueText(field *db.SLField, value interface{}, boolText func(bool) string, directory *Directory) string {
	switch v := value.(type) {
	case nil:
		return ""
	case db.SLRecordWriter:
		return directory.WriterName(v)
	case string:
		switch field.Type {
		case db.SingleSelectFieldType:
			return optionName(field, v)
		case db.DateTimeFieldType, db.CreatedAtFieldType, db.UpdatedAtFieldType:
			metadata, _ := field.Metadata.Data().(map[string]interface{})
			withTime, _ := metadata["with_time"].(bool)
			return FormatDate(v, MetadataString(field, "format"), withTime)
		default:
			return v
		}
	case float64:
		if field.Type == db.NumberFieldType {
			return FormatNumber(v, MetadataString(field, "format"))
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return boolText(v)
	case map[string]interface{}:
		return URLText(v)
	case []interface{}:
		if field.Type == db.MemberFieldType {
			return directory.MemberNames(v)
		}
		if field.Type == db.RelationFieldType {
			return strings.Join(directory.RecordTitles(field, v), ", ")
		}
		names := make([]string, 0, len(v))
		if field.Type == db.AttachmentFieldType {
			for _, value := range v {
				if attachment, ok := value.(map[string]interface{}); ok {
					if name, ok := attachment["name"].(string); ok && name != "" {
						names = append(names, name)
					}
				}
			}
			return strings.Join(names, ", ")
		}
		for _, uid := range v {
			if uid, ok := uid.(string); ok {
				if name := optionName(field, uid); name != "" {
					names = append(names, name)
				}
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

// MetadataString returns the string property of the field metadata, empty if it has none.
func MetadataString(field *db.SLField, key string) string {
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	value, _ := metadata[key].(string)
	return value
}

func optionName(field *db.SLField, uid string) string {
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	options, _ := metadata["options"].([]interface{})
	for _, option := range options {
		if option, ok := option.(map[string]interface{}); ok && option["uid"] == uid {
			name, _ := option["name"].(string)
			return name
		}
	}
	return ""
}

var numberFormatPattern = regexp.MustCompile(`^([^0-9]*)(0(?:,000)?)(?:\.(0+))?(%?)$`)

// FormatNumber formats the number by the frontend number format, e.g. "0,000.00", "0%" and "¥0,000.00".
func FormatNumber(value float64, format string) string {
	if format == "" {
		format = "0"
	}
	m := numberFormatPattern.FindStringSubmatch(format)
	if m == nil {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	prefix, intPart, decimals, percent := m[1], m[2], m[3], m[4]
	if percent != "" {
		value *= 100
	}

	// Round half away from zero as toLocaleString of the frontend, FormatFloat rounds half to even.
	scale := math.Pow10(len(decimals))
	text := strconv.FormatFloat(math.Round(math.Abs(value)*scale)/scale, 'f', len(decimals), 64)
	if strings.Contains(intPart, ",") {
		integer, fraction, _ := strings.Cut(text, ".")
		var b strings.Builder
		for i, c := range integer {
			if i > 0 && (len(integer)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(c)
		}
		text = b.String() + lo.Ternary(fraction == "", "", "."+fraction)
	}
	return lo.Ternary(value < 0, "-", "") + prefix + text + percent
}

var dateFormatReplacer = strings.NewReplacer("YYYY", "2006", "MM", "01", "DD", "02")

// FormatDate formats the RFC 3339 time in local time zone by the frontend date format, e.g. "YYYY/MM/DD".
func FormatDate(value, format string, withTime bool) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return ""
	}
	if format == "" {
		format = "YYYY/MM/DD"
	}
	layout := dateFormatReplacer.Replace(format)
	if withTime {
		layout += " 15:04:05"
	}
	return t.Local().Format(layout)
}
