package dto

import (
	"time"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/notify"
)

// InboxResp is a page of the records the user is told of.
type InboxResp struct {
	// Items are the records, the ones needing an action first and then the latest.
	Items []*InboxItem `json:"items"`
	// Total is the number of the records, regardless of limit and offset.
	Total int64 `json:"total"`
	// Users are the users and bots referenced by the items on this page.
	Users []*UserBrief `json:"users"`
	// Workflows are the workflows referenced by the items on this page.
	Workflows []*WorkflowName `json:"workflows"`
} // @name InboxResp

// InboxItem is a record with what the user is told of it.
type InboxItem struct {
	// ProjectUID identifies the project containing the record.
	ProjectUID string `json:"projectUID"`
	// ProjectName is the project's display name.
	ProjectName string `json:"projectName"`
	// TableUID identifies the table containing the record.
	TableUID string `json:"tableUID"`
	// TableName is the table's display name.
	TableName string `json:"tableName"`
	// RecordUID identifies the record within the table.
	RecordUID string `json:"recordUID"`
	// Title is the text of the primary field.
	Title string `json:"title"`
	// Reasons are why the user is told of it, the unread ones with the ones needing an action first, and then the latest of the others.
	Reasons []*InboxReason `json:"reasons"`
} // @name InboxItem

// InboxReason is why the user is told of a record. A question or a task waiting for the user needs an action, the others are only to know.
type InboxReason struct {
	// Type identifies the reason the user was notified.
	Type db.NotificationType `json:"type" swaggertype:"string" enums:"asked,waiting,mentioned,assigned,ended"`
	// StageName is the name of the stage of the task, only for waiting and ended.
	StageName string `json:"stageName,omitempty"`
	// Actor is the user or the workflow causing it, absent if it is the server.
	Actor *db.SLRecordWriter `json:"actor,omitempty"`
	// Comment is the question, the mention or the report, absent if there is none.
	Comment *collab.Comment `json:"comment,omitempty"`
	// Unread reports whether it is still in the inbox: the user has neither seen nor dismissed it, and what it asks for is not done.
	Unread bool `json:"unread"`
	// CreatedAt records when this reason last occurred.
	CreatedAt time.Time `json:"createdAt"`
} // @name InboxReason

// ToInboxItem converts the item of the inbox.
func ToInboxItem(item *notify.Item) *InboxItem {
	resp := &InboxItem{
		ProjectUID:  item.Project.UID,
		ProjectName: item.Project.Name,
		TableUID:    item.Table.UID,
		TableName:   item.Table.Name,
		RecordUID:   item.Record.UID,
		Title:       item.Title,
		Reasons:     make([]*InboxReason, 0, len(item.Reasons)),
	}
	for _, r := range item.Reasons {
		reason := &InboxReason{Type: r.Type, StageName: r.StageName, Actor: writerOf(r.Actor()), Unread: r.DoneAt == nil, CreatedAt: r.CreatedAt}
		if r.Comment != nil {
			reason.Comment = collab.NewComment(item.Record.UID, r.Comment)
		}
		resp.Reasons = append(resp.Reasons, reason)
	}
	return resp
}

// InboxCountResp is what is left in the inbox.
type InboxCountResp struct {
	// Count is the number of the records in the inbox.
	Count int64 `json:"count"`
	// Unread are the records with anything that is done once they are opened, at most 1000 of the latest ones.
	Unread []*InboxRecord `json:"unread"`
} // @name InboxCountResp

// InboxRecord identifies a record in the inbox.
type InboxRecord struct {
	TableUID  string `json:"tableUID"`
	RecordUID string `json:"recordUID"`
} // @name InboxRecord
