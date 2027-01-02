// Package eventstream reads the event stream of the projects for the API: the cursors, the filters and the rendering. It also deletes the expired events.
package eventstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

const (
	// SummaryLength is the number of characters of a summary, the same as the record timeline.
	SummaryLength = 500
	// ValueLimit is the largest JSON size of a value inlined in a list, the same as the record timeline.
	ValueLimit = 1 << 10
	// ScanWindow is the most sequence numbers scanned by a read, so that a filter matching few events is bounded.
	ScanWindow = 10000
	// DefaultLimit and MaxLimit are the number of events of a read.
	DefaultLimit = 100
	MaxLimit     = 1000
	// MaxTables is the most tables of a filter.
	MaxTables = 50
)

var (
	// ErrInvalidCursor means the cursor is malformed, of another project or after the current position.
	ErrInvalidCursor = errors.New("invalid cursor")
	// ErrCursorExpired means the events after the cursor have been pruned.
	ErrCursorExpired = errors.New("cursor expired")
	// ErrInvalidType means an unknown event type in a filter.
	ErrInvalidType = errors.New("invalid event type")
)

const cursorVersion = "v1"

// EncodeCursor returns the opaque cursor of the position in the project.
func EncodeCursor(projectID, seq int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%d:%d", cursorVersion, projectID, seq)))
}

// DecodeCursor returns the position of the cursor in the project, it returns ErrInvalidCursor if the cursor is malformed or of another project.
func DecodeCursor(projectID int64, cursor string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, ErrInvalidCursor
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 || parts[0] != cursorVersion {
		return 0, ErrInvalidCursor
	}
	project, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || project != projectID {
		return 0, ErrInvalidCursor
	}
	seq, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || seq < 0 {
		return 0, ErrInvalidCursor
	}
	return seq, nil
}

// EventID returns the stable ID of the event.
func EventID(projectUID string, seq int64) string {
	return "evt_" + projectUID + "_" + strconv.FormatInt(seq, 10)
}

// ParseEventID returns the sequence number of the event ID of the project.
func ParseEventID(projectUID, id string) (int64, bool) {
	rest, ok := strings.CutPrefix(id, "evt_"+projectUID+"_")
	if !ok {
		return 0, false
	}
	seq, err := strconv.ParseInt(rest, 10, 64)
	return seq, err == nil && seq > 0
}

// ParseTypes returns the event types of the comma-separated filter, a prefix such as record.* matches all the types of the record.
// It returns ErrInvalidType for an unknown type.
func ParseTypes(filter string) ([]string, error) {
	var types []string
	for _, item := range strings.Split(filter, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		matched, err := matchTypes(item)
		if err != nil {
			return nil, err
		}
		types = append(types, matched...)
	}
	return lo.Uniq(types), nil
}

// matchTypes returns the defined types of the type or the prefix pattern.
func matchTypes(pattern string) ([]string, error) {
	if prefix, ok := strings.CutSuffix(pattern, ".*"); ok {
		matched := lo.Filter(db.ProjectEventTypes, func(t string, _ int) bool { return strings.HasPrefix(t, prefix+".") })
		if len(matched) == 0 {
			return nil, errors.Wrap(ErrInvalidType, pattern)
		}
		return matched, nil
	}
	if !lo.Contains(db.ProjectEventTypes, pattern) {
		return nil, errors.Wrap(ErrInvalidType, pattern)
	}
	return []string{pattern}, nil
}

// Query is a read of the stream.
type Query struct {
	// After is the position to read after, the current position if FromHead.
	After int64
	// FromHead starts at the current end of the stream, ignoring After.
	FromHead bool
	// Types are the event types to match. An empty list matches all types.
	Types []string
	// TableIDs identify the tables to include. An empty list matches all tables.
	TableIDs []int64
	// BotID only reads the events addressed to the bot or about its tasks, 0 for all.
	BotID int64
	// ExcludeUserID excludes the events written by the user.
	ExcludeUserID int64
	// Limit caps the number of matching events returned by one read.
	Limit int
}

// Page is the result of a read.
type Page struct {
	// Events are the matching events in ascending sequence order.
	Events []*db.ProjectEvent
	// Next is the position to read from next, past the scanned events that do not match.
	Next int64
	// HasMore reports whether more of the stream remains to be scanned after Next.
	HasMore bool
	// Stream is the counter when read.
	Stream *db.ProjectEventStream
}

// Read returns the events after the position matching the query, scanning at most ScanWindow sequence numbers.
// It returns ErrCursorExpired if the position is before the pruned events, and ErrInvalidCursor if it is after the current position.
func Read(ctx context.Context, store db.ProjectEventsStore, projectID int64, q Query) (*Page, error) {
	stream, err := store.Head(ctx, projectID)
	if err != nil {
		return nil, errors.Wrap(err, "get head")
	}
	after := q.After
	if q.FromHead {
		after = stream.LastSeq
	}
	if after < stream.PrunedSeq {
		return &Page{Stream: stream}, ErrCursorExpired
	}
	if after > stream.LastSeq {
		return &Page{Stream: stream}, ErrInvalidCursor
	}
	page := &Page{Next: after, Stream: stream}
	if after == stream.LastSeq {
		return page, nil
	}
	until := min(after+ScanWindow, stream.LastSeq)
	events, err := store.List(ctx, projectID, db.ListProjectEventsOptions{
		After:         after,
		Until:         until,
		Types:         q.Types,
		TableIDs:      q.TableIDs,
		BotID:         q.BotID,
		ExcludeUserID: q.ExcludeUserID,
		Limit:         q.Limit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "list events")
	}
	page.Events = events
	page.Next = until
	if len(events) == q.Limit {
		page.Next = events[len(events)-1].Seq
	}
	page.HasMore = page.Next < stream.LastSeq
	return page, nil
}

// TruncateText returns the first n characters of s and whether it is cut.
func TruncateText(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	return string([]rune(s)[:n]), true
}

// ValueText returns the display text of a value, the raw JSON if it has no text, e.g. the options of a deleted field.
func ValueText(field *db.SLField, raw []byte, boolText func(bool) string, directory *routeutil.Directory) string {
	if len(raw) == 0 {
		return "∅"
	}
	var value interface{}
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	if text := collab.ValueText(field, value, boolText, directory); text != "" {
		return text
	}
	return string(raw)
}

// Renderer turns the events of a project into the API objects.
type Renderer struct {
	// DB loads the related records and users needed to render events.
	DB *gorm.DB
	// Project provides the project context for the events being rendered.
	Project *db.Project
	// Tr translates the summaries.
	Tr func(key string, args ...interface{}) string
	// Full keeps the values larger than ValueLimit, for reading a single event.
	Full bool
}

// Render returns the objects of the events in the same order.
func (r *Renderer) Render(ctx context.Context, events []*db.ProjectEvent) ([]*dto.Event, error) {
	datas := make([]db.ProjectEventData, len(events))
	tableIDs, commentIDs, memberIDs := []int64{}, []int64{}, []int64{}
	for i, e := range events {
		if err := json.Unmarshal(e.Data, &datas[i]); err != nil {
			return nil, errors.Wrapf(err, "decode event %d", e.Seq)
		}
		if e.CommentID != 0 {
			commentIDs = append(commentIDs, e.CommentID)
		}
		if len(datas[i].Changes) > 0 {
			tableIDs = append(tableIDs, e.TableID)
			for _, c := range datas[i].Changes {
				if c.FieldType == db.MemberFieldType {
					for _, raw := range [][]byte{c.OldValue, c.NewValue} {
						var value interface{}
						_ = json.Unmarshal(raw, &value)
						memberIDs = append(memberIDs, routeutil.MemberIDs(value)...)
					}
				}
			}
		}
	}

	fields := map[int64]map[string]*db.SLField{}
	for _, id := range lo.Uniq(tableIDs) {
		list, err := db.NewSLFieldsStore(r.DB).ListByTableID(ctx, id)
		if err != nil {
			return nil, errors.Wrap(err, "list fields")
		}
		fields[id] = lo.KeyBy(list, func(f *db.SLField) string { return f.UID })
	}
	var users []*db.User
	if memberIDs = lo.Uniq(memberIDs); len(memberIDs) > 0 {
		var err error
		if users, err = db.NewUsersStore(r.DB).ListByIDs(ctx, memberIDs); err != nil {
			return nil, errors.Wrap(err, "list users")
		}
	}
	directory := routeutil.NewDirectory(users, nil, nil).WithRecords(ctx, r.DB, r.Project.ID)
	links := map[*db.SLField][]json.RawMessage{}
	for i, e := range events {
		for _, c := range datas[i].Changes {
			if field := fields[e.TableID][c.FieldUID]; field != nil && c.FieldType == db.RelationFieldType {
				links[field] = append(links[field], json.RawMessage(c.OldValue), json.RawMessage(c.NewValue))
			}
		}
	}
	if err := directory.PreloadLinks(links); err != nil {
		return nil, err
	}
	comments := map[int64]*db.SLRecordComment{}
	if commentIDs = lo.Uniq(commentIDs); len(commentIDs) > 0 {
		var list []*db.SLRecordComment
		if err := r.DB.WithContext(ctx).Where("id IN ?", commentIDs).Find(&list).Error; err != nil {
			return nil, errors.Wrap(err, "list comments")
		}
		comments = lo.KeyBy(list, func(c *db.SLRecordComment) int64 { return c.ID })
	}
	boolText := func(v bool) string { return r.Tr(lo.Ternary(v, "common::yes", "common::no")) }

	out := make([]*dto.Event, len(events))
	for i, e := range events {
		item := &dto.Event{
			ID:         EventID(r.Project.UID, e.Seq),
			Type:       e.Type,
			Cursor:     EncodeCursor(e.ProjectID, e.Seq),
			ProjectUID: r.Project.UID,
			OccurredAt: e.CreatedAt,
			TableUID:   e.TableUID,
			RecordUID:  e.RecordUID,
			Actor: dto.EventActor{
				Kind:       string(e.ActorKind),
				UserID:     e.ActorUserID,
				WorkflowID: e.ActorWorkflowID,
			},
			Addressed: lo.Ternary(e.Addressed == nil, []int64{}, []int64(e.Addressed)),
		}
		data := datas[i]
		item.Agents = data.Agents
		var summary string
		switch e.Type {
		case db.EventRecordCreated, db.EventRecordUpdated, db.EventRecordDeleted:
			item.Ref = fmt.Sprintf("/projects/%s/events/%s", r.Project.UID, item.ID)
			texts := make([]string, 0, len(data.Changes))
			for _, c := range data.Changes {
				change := &dto.EventChange{FieldUID: c.FieldUID, FieldLabel: c.FieldLabel, FieldType: string(c.FieldType)}
				if r.Full || (len(c.OldValue) <= ValueLimit && len(c.NewValue) <= ValueLimit) {
					change.OldValue, change.NewValue = json.RawMessage(c.OldValue), json.RawMessage(c.NewValue)
				} else {
					change.Truncated, item.Truncated = true, true
				}
				item.Changes = append(item.Changes, change)
				if e.Type == db.EventRecordUpdated {
					field := &db.SLField{UID: c.FieldUID, Label: c.FieldLabel, Type: c.FieldType}
					if current, ok := fields[e.TableID][c.FieldUID]; ok && current.Type == c.FieldType {
						field = current
					}
					texts = append(texts, fmt.Sprintf("%s: %s → %s", c.FieldLabel, ValueText(field, c.OldValue, boolText, directory), ValueText(field, c.NewValue, boolText, directory)))
				}
			}
			switch e.Type {
			case db.EventRecordCreated:
				summary = r.Tr("record::timeline_created")
			case db.EventRecordDeleted:
				summary = r.Tr("record::timeline_deleted")
			default:
				summary = strings.Join(texts, "; ")
			}
		case db.EventCommentCreated, db.EventCommentUpdated, db.EventCommentDeleted, db.EventAttentionResolved:
			item.Ref = fmt.Sprintf("/projects/%s/tables/%s/records/%s/comments/%d", r.Project.UID, e.TableUID, e.RecordUID, e.CommentID)
			comment := &dto.EventComment{ID: e.CommentID, RootID: data.RootID, ReplyToID: data.ReplyToID, Kind: data.Kind, Mentions: []dto.Mention{}, Deleted: true}
			if c, ok := comments[e.CommentID]; ok {
				content := c.Content()
				comment.Kind, comment.EditedAt, comment.Deleted = string(c.Kind), c.EditedAt, c.DeletedAt != nil
				comment.Report, comment.Attention, comment.Answers = content.Report, content.Attention, content.Answers
				for _, m := range c.Mentions {
					comment.Mentions = append(comment.Mentions, dto.Mention{UserID: m.UserID, IsBot: m.IsBot})
				}
				if !comment.Deleted {
					summary = c.Body
				}
			}
			if e.Type == db.EventCommentDeleted {
				summary = r.Tr("events::summary_comment_deleted")
			} else if comment.Deleted {
				summary = r.Tr("events::summary_comment_unavailable")
			}
			if data.Attention != nil {
				item.Attention = &dto.EventAttention{Status: string(data.Attention.Status), AnswerID: data.Attention.AnswerID}
			}
			item.Comment = comment
		case db.EventRecordAction:
			item.Ref = fmt.Sprintf("/projects/%s/tables/%s/records/%s", r.Project.UID, e.TableUID, e.RecordUID)
			if a := data.Action; a != nil {
				item.Action = &dto.EventAction{FieldUID: a.FieldUID, FieldLabel: a.FieldLabel, ActionUID: a.ActionUID, Name: a.Name}
				if a.Value != nil {
					item.Action.Value, _ = json.Marshal(a.Value)
				}
				summary = lo.Ternary(a.ActionUID != "", r.Tr("events::summary_action", a.Name), r.Tr("events::summary_value", a.FieldLabel, a.Name))
			}
		case db.EventTableDeleted:
			item.Table = &dto.EventTable{Name: data.TableName}
			summary = r.Tr("events::summary_table_deleted", data.TableName)
		}
		var cut bool
		item.Summary, cut = TruncateText(summary, SummaryLength)
		item.Truncated = item.Truncated || cut
		out[i] = item
	}
	return out, nil
}
