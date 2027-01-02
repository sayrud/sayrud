package db

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ NotificationsStore = (*notifications)(nil)

// Notifications is the default instance of the NotificationsStore.
var Notifications NotificationsStore

// NotificationsStore stores what the people are told of the records, at most one notification of each type for a user and a record.
type NotificationsStore interface {
	// Notify opens the notifications. The previous one of the same user, record and type is replaced, keeping the time it is due to be emailed.
	Notify(ctx context.Context, list []*Notification) error
	// Close marks the matching open notifications as done, and returns the users they belong to.
	Close(ctx context.Context, opts CloseNotificationsOptions) ([]int64, error)
	// ListRecords returns the records with the notifications of the user matching the filter, along with the total count. The latest come first, after the ones
	// needing an action if only the open ones are listed. The deleted records and the ones the user can no longer access are left out, here and below.
	ListRecords(ctx context.Context, opts ListNotifiedRecordsOptions) ([]*NotifiedRecord, int64, error)
	// CountRecords returns the number of the records with open notifications of the user.
	CountRecords(ctx context.Context, userID int64) (int64, error)
	// ListByRecords returns the notifications of the user on the records matching the filter.
	ListByRecords(ctx context.Context, userID int64, recordIDs []int64, filter NotificationFilter) ([]*Notification, error)
	// ListUnread returns at most limit records with open notifications of the user which are done once the record is opened, without the total count.
	ListUnread(ctx context.Context, userID int64, limit int) ([]*NotifiedRecord, error)
	// ClaimDue returns the open notifications to email of a user with any due by now, nil if there is none. They are leased until the time: the other instances
	// skip them, and they are due again if they are not settled by then.
	ClaimDue(ctx context.Context, now, lease time.Time) ([]*Notification, error)
	// SettleEmail sets when the notifications leased until the time are due again, nil if they have been emailed.
	SettleEmail(ctx context.Context, ids []int64, lease time.Time, at *time.Time) error
	// Prune deletes at most limit notifications done before doneBefore or created before openBefore, and returns the number deleted.
	Prune(ctx context.Context, doneBefore, openBefore time.Time, limit int) (int64, error)
}

func NewNotificationsStore(db *gorm.DB) NotificationsStore {
	return &notifications{db}
}

// NotificationType is why a user is told of a record.
type NotificationType string

const (
	// NotificationAsked is a pending question for the user.
	NotificationAsked NotificationType = "asked"
	// NotificationWaiting is a task waiting for the user to review it or to unblock its agent.
	NotificationWaiting NotificationType = "waiting"
	// NotificationMentioned is a comment mentioning the user.
	NotificationMentioned NotificationType = "mentioned"
	// NotificationAssigned means the user is put in a member field.
	NotificationAssigned NotificationType = "assigned"
	// NotificationEnded is the end of a task of the user.
	NotificationEnded NotificationType = "ended"
)

// NotificationTypes are all the types in the order shown to the users, the ones needing an action first.
var NotificationTypes = []NotificationType{NotificationAsked, NotificationWaiting, NotificationMentioned, NotificationAssigned, NotificationEnded}

// notificationActions are the types which are only done once the reason is gone, the others are done once the record is opened.
var notificationActions = []NotificationType{NotificationAsked, NotificationWaiting}

// NeedsAction reports whether the user has something to do, rather than only to know.
func (t NotificationType) NeedsAction() bool {
	return lo.Contains(notificationActions, t)
}

// NotificationFilter is which notifications of a user to list.
type NotificationFilter string

const (
	// NotificationFilterUnread are the open ones, as is any other value.
	NotificationFilterUnread NotificationFilter = "unread"
	// NotificationFilterAll are the open and the done ones.
	NotificationFilterAll NotificationFilter = "all"
	// NotificationFilterMentioned are the comments to the user, the mentions and the questions, both open and done.
	NotificationFilterMentioned NotificationFilter = "mentioned"
)

// where restricts the query of the notifications named n.
func (f NotificationFilter) where(q *gorm.DB) *gorm.DB {
	switch f {
	case NotificationFilterAll:
		return q
	case NotificationFilterMentioned:
		return q.Where("n.type IN ?", []NotificationType{NotificationMentioned, NotificationAsked})
	default:
		return q.Where("n.done_at IS NULL")
	}
}

// Notification tells a user of a record.
type Notification struct {
	// ID is the primary key.
	ID int64 `gorm:"primarykey"`
	// UserID is who is told.
	UserID int64 `gorm:"not null;uniqueIndex:idx_notifications_user_record_type,priority:1;index:idx_notifications_open,where:done_at IS NULL"`
	// SLRecordID identifies the record the notification concerns.
	SLRecordID int64 `gorm:"not null;uniqueIndex:idx_notifications_user_record_type,priority:2;index"`
	// Type identifies the reason for notifying the user about this record.
	Type NotificationType `gorm:"type:varchar(16);not null;uniqueIndex:idx_notifications_user_record_type,priority:3"`
	// SLTableID identifies the table containing the record.
	SLTableID int64 `gorm:"not null"`
	// ProjectID identifies the project containing the table.
	ProjectID int64 `gorm:"not null"`
	// CommentID is the comment with the mention, the question, or the report changing the stage; 0 if there is none.
	CommentID int64 `gorm:"not null;default:0"`
	// Stage is the stage of the task for waiting and ended, an option of the stage field.
	Stage TaskStage `gorm:"type:varchar(32);not null;default:''"`
	// ActorUserID identifies the user or bot that caused the notification, if any.
	ActorUserID int64 `gorm:"not null;default:0"`
	// ActorWorkflowID identifies the workflow that caused the notification, if any.
	ActorWorkflowID int64 `gorm:"not null;default:0"`
	// CreatedAt is the time of the latest reason.
	CreatedAt time.Time `gorm:"not null"`
	// DoneAt is when the user has seen or dismissed it, or the reason is gone; nil while it is in the inbox.
	DoneAt *time.Time
	// EmailAt is when it is due to be emailed if it is still open, nil if it is not or has been emailed.
	EmailAt *time.Time `gorm:"index:idx_notifications_email,where:email_at IS NOT NULL"`
}

// Actor returns the user or the workflow causing the notification.
func (n *Notification) Actor() SLRecordWriter {
	return NewSLRecordWriter(n.ActorUserID, n.ActorWorkflowID)
}

// NotifiedRecord is a record with notifications.
type NotifiedRecord struct {
	// ProjectID identifies the project containing the record.
	ProjectID int64
	// SLTableID identifies the table containing the record.
	SLTableID int64
	// SLRecordID identifies the record whose notifications are grouped together.
	SLRecordID int64
	// TableUID is the public identifier of the table.
	TableUID string
	// RecordUID is the public identifier of the record within the table.
	RecordUID string
	// NeedsAction reports whether any of the open notifications does.
	NeedsAction bool
	// LatestAt is the time of the latest one.
	LatestAt time.Time
}

// CloseNotificationsOptions are the conditions of the notifications to close, the zero ones match any.
type CloseNotificationsOptions struct {
	// UserID restricts the update to a single recipient.
	UserID int64
	// SLRecordID restricts the update to notifications about one record.
	SLRecordID int64
	// CommentID restricts the update to notifications caused by one comment.
	CommentID int64
	// Types are the notification types to close, empty for all types.
	Types []NotificationType
	// Informational only matches the ones which do not need an action.
	Informational bool
}

// ListNotifiedRecordsOptions are the options of listing the records with notifications.
type ListNotifiedRecordsOptions struct {
	// UserID identifies the recipient whose records to list.
	UserID int64
	// RecordIDs restricts the records if not empty.
	RecordIDs []int64
	// Filter selects unread notifications, all notifications, or mentions and questions.
	Filter NotificationFilter
	// Limit caps the number of records returned.
	Limit int
	// Offset is the number of matching records to skip.
	Offset int
}

type notifications struct {
	*gorm.DB
}

// notifyBatch is the number of the notifications saved by a statement, whose parameters are limited.
const notifyBatch = 500

func (db *notifications) Notify(ctx context.Context, list []*Notification) error {
	if len(list) == 0 {
		return nil
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "sl_record_id"}, {Name: "type"}},
		DoUpdates: append(
			clause.AssignmentColumns([]string{"comment_id", "stage", "actor_user_id", "actor_workflow_id", "created_at", "done_at"}),
			clause.Assignment{Column: clause.Column{Name: "email_at"}, Value: gorm.Expr("LEAST(notifications.email_at, excluded.email_at)")},
		),
	}).CreateInBatches(&list, notifyBatch).Error; err != nil {
		return errors.Wrap(err, "upsert")
	}
	return nil
}

func (db *notifications) Close(ctx context.Context, opts CloseNotificationsOptions) ([]int64, error) {
	q := db.WithContext(ctx).Model(&Notification{}).Where("done_at IS NULL")
	if opts.UserID != 0 {
		q = q.Where("user_id = ?", opts.UserID)
	}
	if opts.SLRecordID != 0 {
		q = q.Where("sl_record_id = ?", opts.SLRecordID)
	}
	if opts.CommentID != 0 {
		q = q.Where("comment_id = ?", opts.CommentID)
	}
	if len(opts.Types) > 0 {
		q = q.Where("type IN ?", opts.Types)
	}
	if opts.Informational {
		q = q.Where("type NOT IN ?", notificationActions)
	}
	var closed []*Notification
	if err := q.Clauses(clause.Returning{Columns: []clause.Column{{Name: "user_id"}}}).Model(&closed).
		Updates(map[string]interface{}{"done_at": gorm.Expr("now()"), "email_at": nil}).Error; err != nil {
		return nil, errors.Wrap(err, "update")
	}
	return lo.Uniq(lo.Map(closed, func(n *Notification, _ int) int64 { return n.UserID })), nil
}

// visible joins the notifications of the user with the live records of the projects the user is a member of.
func (db *notifications) visible(ctx context.Context, userID int64) *gorm.DB {
	return db.WithContext(ctx).Table("notifications n").
		Joins("JOIN sl_records r ON r.id = n.sl_record_id AND r.deleted_at IS NULL").
		Joins("JOIN sl_tables t ON t.id = n.sl_table_id AND t.deleted_at IS NULL").
		Joins("JOIN projects p ON p.id = n.project_id AND p.deleted_at IS NULL").
		Where("n.user_id = ? AND (p.owner_user_id = ? OR EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = p.id AND m.user_id = ? AND m.deleted_at IS NULL))", userID, userID, userID)
}

func (db *notifications) ListRecords(ctx context.Context, opts ListNotifiedRecordsOptions) ([]*NotifiedRecord, int64, error) {
	q := opts.Filter.where(db.visible(ctx, opts.UserID))
	if len(opts.RecordIDs) > 0 {
		q = q.Where("n.sl_record_id IN ?", opts.RecordIDs)
	}
	order := "latest_at DESC, sl_record_id DESC"
	// The done ones keep their places among the others.
	if opts.Filter != NotificationFilterAll && opts.Filter != NotificationFilterMentioned {
		order = "needs_action DESC, " + order
	}
	var total int64
	if err := q.Session(&gorm.Session{}).Distinct("n.sl_record_id").Count(&total).Error; err != nil {
		return nil, 0, errors.Wrap(err, "count")
	}
	var records []*NotifiedRecord
	if err := q.Select("n.project_id, n.sl_table_id, n.sl_record_id, t.uid AS table_uid, r.uid AS record_uid, "+
		"bool_or(n.done_at IS NULL AND n.type IN ?) AS needs_action, MAX(n.created_at) AS latest_at", notificationActions).
		Group("n.project_id, n.sl_table_id, n.sl_record_id, t.uid, r.uid").
		Order(order).Limit(opts.Limit).Offset(opts.Offset).Scan(&records).Error; err != nil {
		return nil, 0, errors.Wrap(err, "scan")
	}
	return records, total, nil
}

func (db *notifications) CountRecords(ctx context.Context, userID int64) (int64, error) {
	var count int64
	if err := db.visible(ctx, userID).Where("n.done_at IS NULL").Distinct("n.sl_record_id").Count(&count).Error; err != nil {
		return 0, errors.Wrap(err, "count")
	}
	return count, nil
}

func (db *notifications) ListByRecords(ctx context.Context, userID int64, recordIDs []int64, filter NotificationFilter) ([]*Notification, error) {
	var list []*Notification
	if len(recordIDs) == 0 {
		return list, nil
	}
	if err := filter.where(db.WithContext(ctx).Table("notifications n")).Where("n.user_id = ? AND n.sl_record_id IN ?", userID, recordIDs).
		Order("n.created_at DESC, n.id DESC").Find(&list).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return list, nil
}

func (db *notifications) ListUnread(ctx context.Context, userID int64, limit int) ([]*NotifiedRecord, error) {
	var records []*NotifiedRecord
	if err := db.visible(ctx, userID).Where("n.done_at IS NULL AND n.type NOT IN ?", notificationActions).
		Select("DISTINCT n.sl_record_id, t.uid AS table_uid, r.uid AS record_uid").Order("n.sl_record_id DESC").Limit(limit).Scan(&records).Error; err != nil {
		return nil, errors.Wrap(err, "scan")
	}
	return records, nil
}

func (db *notifications) ClaimDue(ctx context.Context, now, lease time.Time) ([]*Notification, error) {
	var claimed []*Notification
	// Claiming the due ones first leaves a user to the instance which locks them, the ones due later go along with them.
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var due []*Notification
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Select("id", "user_id").
			Where("email_at <= ? AND done_at IS NULL", now).Order("email_at, id").Limit(1).Find(&due).Error; err != nil {
			return errors.Wrap(err, "find due")
		}
		if len(due) == 0 {
			return nil
		}
		if err := tx.Model(&claimed).Clauses(clause.Returning{}).
			Where("user_id = ? AND email_at IS NOT NULL AND done_at IS NULL", due[0].UserID).Update("email_at", lease).Error; err != nil {
			return errors.Wrap(err, "lease")
		}
		return nil
	})
	return claimed, err
}

func (db *notifications) SettleEmail(ctx context.Context, ids []int64, lease time.Time, at *time.Time) error {
	if err := db.WithContext(ctx).Model(&Notification{}).Where("id IN ? AND email_at = ?", ids, lease).Update("email_at", at).Error; err != nil {
		return errors.Wrap(err, "update")
	}
	return nil
}

func (db *notifications) Prune(ctx context.Context, doneBefore, openBefore time.Time, limit int) (int64, error) {
	result := db.WithContext(ctx).Exec("DELETE FROM notifications WHERE id IN (SELECT id FROM notifications WHERE done_at < ? OR created_at < ? ORDER BY id LIMIT ?)", doneBefore, openBefore, limit)
	if result.Error != nil {
		return 0, errors.Wrap(result.Error, "delete")
	}
	return result.RowsAffected, nil
}
