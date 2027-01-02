package notify

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
)

const (
	// maxItems is the most records in a digest, the others are only counted.
	maxItems = 20
	// textLength is the number of characters shown of a comment.
	textLength = 300
)

// Digest is what a user is told at once.
type Digest struct {
	// User is the recipient of the digest.
	User *db.User
	// Locale is in the language of the user.
	Locale i18n.Locale
	// SiteName is the application name shown in the digest.
	SiteName string
	// SiteURL is the base URL for record links, without a trailing slash.
	SiteURL string
	// Items are the records in the digest, with those requiring action first.
	Items []*Item
	// More counts additional records omitted from the digest.
	More int
}

// Subject tells the reason and the title of a single record, or the number of the records.
func (d *Digest) Subject() string {
	if len(d.Items) != 1 || d.More > 0 {
		return fmt.Sprintf("[%s] %s", d.SiteName, d.Locale.Translate("notify::subject", len(d.Items)+d.More))
	}
	return fmt.Sprintf("[%s] %s · %s", d.SiteName, d.Items[0].Title, d.reason(d.Items[0], d.Items[0].Reasons[0]))
}

// Text returns the digest as plain text.
func (d *Digest) Text() string {
	var b strings.Builder
	for _, item := range d.Items {
		fmt.Fprintf(&b, "%s\n%s / %s\n", item.Title, item.Project.Name, item.Table.Name)
		for _, reason := range item.Reasons {
			fmt.Fprintf(&b, "- %s\n", d.reason(item, reason))
			if reason.Comment == nil {
				continue
			}
			if text := collab.MentionText(reason.Comment.Body, item.Directory.UserName, textLength); text != "" {
				fmt.Fprintf(&b, "  %s\n", text)
			}
		}
		fmt.Fprintf(&b, "%s\n\n", d.RecordURL(item))
	}
	if d.More > 0 {
		b.WriteString(d.Locale.Translate("notify::more", d.More) + "\n\n")
	}
	b.WriteString(d.Locale.Translate("notify::inbox", d.SiteURL+"/inbox") + "\n")
	b.WriteString(d.Locale.Translate("notify::preferences", d.SiteURL+"/settings/preferences") + "\n")
	return b.String()
}

// RecordURL returns the address opening the record.
func (d *Digest) RecordURL(item *Item) string {
	return fmt.Sprintf("%s/base/%s/%s?record=%s", d.SiteURL, url.PathEscape(item.Project.UID), url.PathEscape(item.Table.UID), url.QueryEscape(item.Record.UID))
}

func (d *Digest) reason(item *Item, r *Reason) string {
	actor := lo.CoalesceOrEmpty(item.Directory.WriterName(r.Actor()), d.Locale.Translate("notify::someone"))
	switch r.Type {
	case db.NotificationAsked:
		return d.Locale.Translate("notify::asked", actor)
	case db.NotificationWaiting:
		return d.Locale.Translate("notify::waiting", lo.CoalesceOrEmpty(r.StageName, string(r.Stage)))
	case db.NotificationMentioned:
		return d.Locale.Translate("notify::mentioned", actor)
	case db.NotificationAssigned:
		return d.Locale.Translate("notify::assigned", actor)
	default:
		return d.Locale.Translate("notify::ended")
	}
}
