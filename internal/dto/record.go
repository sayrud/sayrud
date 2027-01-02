package dto

import (
	"encoding/json"
	"time"

	"github.com/wuhan005/sayrud/internal/db"
)

// Record is the schemaless table record returned by the management API.
type Record struct {
	// UID is the record UID, unique in the table.
	UID string `json:"uid"`
	// TableUID is the table of the record.
	TableUID string `json:"tableUID"`
	// Data is the cell values keyed by field UID, the system fields are not in it.
	Data map[string]interface{} `json:"data"`
	// CreatedAt is the creation time, the values of the created_at fields.
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt is the time of the last write, the values of the updated_at fields.
	UpdatedAt time.Time `json:"updatedAt"`
	// CreatedBy is the user or workflow creating the record, the values of the created_by fields; absent if unknown.
	CreatedBy *db.SLRecordWriter `json:"createdBy,omitempty"`
	// UpdatedBy is the user or workflow last writing the record, the values of the updated_by fields; absent if unknown.
	UpdatedBy *db.SLRecordWriter `json:"updatedBy,omitempty"`
	// CommentCount is the number of the comments, absent if none; it is always absent for the public shares.
	CommentCount int64 `json:"commentCount,omitempty"`
	// Attention is the pending question of a bot on the record, absent if there is none; it is always absent for the public shares.
	Attention *db.RecordAttention `json:"attention,omitempty"`
	// Request is what has been asked of the writer of a field, absent if there is nothing or it has been answered; it is always absent for the public shares.
	Request *db.RecordRequest `json:"request,omitempty"`
} // @name SLRecord

func ToRecord(table *db.SLTable, record *db.SLRecord) *Record {
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)

	return &Record{
		UID:          record.UID,
		TableUID:     table.UID,
		Data:         data,
		CreatedAt:    record.CreatedAt,
		UpdatedAt:    record.UpdatedAt,
		CreatedBy:    writerOf(record.CreatedBy()),
		UpdatedBy:    writerOf(record.UpdatedBy()),
		CommentCount: record.CommentCount,
		Attention:    record.Attention,
		Request:      record.Request,
	}
}

func writerOf(writer db.SLRecordWriter) *db.SLRecordWriter {
	if writer.IsZero() {
		return nil
	}
	return &writer
}

func ToRecords(table *db.SLTable, records []*db.SLRecord) []*Record {
	result := make([]*Record, 0, len(records))
	for _, record := range records {
		result = append(result, ToRecord(table, record))
	}
	return result
}

// ListRecordsResp is the response of the record list and query.
type ListRecordsResp struct {
	// Records are the matching records on this page in query order.
	Records []*Record `json:"records"`
	// Total is the number of records matching the query, regardless of limit and offset.
	Total int64 `json:"total"`
} // @name ListRecordsResp

// RecordLink is a link referring to a record.
type RecordLink struct {
	// Path is relative to the site.
	Path string `json:"path"`
} // @name RecordLink

// RecordReference is all that is told of a record in another project.
type RecordReference struct {
	// Link is the link looked up.
	Link string `json:"link"`
	// Title is the text of the primary field, the UID of the record if it is empty.
	Title string `json:"title"`
	// Stage is the stage of an agent task, absent for the other records.
	Stage *ReferenceStage `json:"stage,omitempty"`
} // @name RecordReference

// ReferenceStage is the option of the stage field.
type ReferenceStage struct {
	// UID is e.g. optWorking or optEnded, it does not change when the option is renamed.
	UID string `json:"uid"`
	// Name is the current label of the stage option.
	Name string `json:"name"`
	// Color is the color index of the stage option.
	Color int `json:"color"`
} // @name ReferenceStage

// TaskMetrics tell how much attention an agent task has taken.
type TaskMetrics struct {
	// DurationSeconds is the time from the creation to the end, or to now.
	DurationSeconds int64 `json:"durationSeconds"`
	// WaitingSeconds is the time spent waiting for an answer, in review, blocked, or failed.
	WaitingSeconds int64 `json:"waitingSeconds"`
	// Interventions is the number of distinct periods of waiting for a person. Consecutive waiting stages count once.
	Interventions int `json:"interventions"`
	// SentBack is how often it was worked on and submitted again after a review.
	SentBack int `json:"sentBack"`
} // @name TaskMetrics

// ToTaskMetrics converts the metrics.
func ToTaskMetrics(m db.TaskMetrics) TaskMetrics {
	return TaskMetrics{DurationSeconds: int64(m.Duration.Seconds()), WaitingSeconds: int64(m.Waiting.Seconds()), Interventions: m.Interventions, SentBack: m.SentBack}
}

// TaskMetricsSummary sums up the tasks which have ended.
type TaskMetricsSummary struct {
	// Ended counts all tasks that ended in the period.
	Ended int `json:"ended"`
	// Completed counts tasks that ended as completed or merged, including tasks without an outcome field.
	Completed int `json:"completed"`
	// WithPeople is the number of the ended tasks which have needed people.
	WithPeople int `json:"withPeople"`
	// WaitingSeconds is the average time an ended task spent waiting for people.
	WaitingSeconds int64 `json:"waitingSeconds"`
	// DurationSeconds is the average duration of an ended task.
	DurationSeconds int64 `json:"durationSeconds"`
	// SentBack is the total of the tasks.
	SentBack int `json:"sentBack"`
} // @name TaskMetricsSummary

// ProjectTaskMetrics are the metrics of the agent tasks of a project.
type ProjectTaskMetrics struct {
	// Tables are all the tables of agent tasks.
	Tables []TaskTable `json:"tables"`
	// Total summarizes tasks that ended in the selected weeks.
	Total TaskMetricsSummary `json:"total"`
	// Previous summarizes tasks that ended in the same number of preceding weeks.
	Previous TaskMetricsSummary `json:"previous"`
	// Weeks are the weeks the newest first, also the ones without any task.
	Weeks []TaskMetricsWeek `json:"weeks"`
	// Agents are the bots which have worked on the tasks, the ones with the most tasks first.
	Agents []TaskMetricsAgent `json:"agents"`
	// Tasks are the 10 tasks which have waited the longest for people.
	Tasks []CostlyTask `json:"tasks"`
} // @name ProjectTaskMetrics

// TaskTable is a table of agent tasks.
type TaskTable struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
} // @name TaskTable

// TaskMetricsWeek is the summary of the tasks which have ended in a week.
type TaskMetricsWeek struct {
	// Start is the Monday, e.g. 2026-12-21.
	Start string `json:"start"`
	// TaskMetricsSummary aggregates the tasks that ended during this week.
	TaskMetricsSummary
} // @name TaskMetricsWeek

// TaskMetricsAgent is the summary of the tasks of a bot.
type TaskMetricsAgent struct {
	// UserID is the bot, 0 for the tasks of nobody.
	UserID int64 `json:"userId"`
	// TaskMetricsSummary aggregates the ended tasks attributed to this bot.
	TaskMetricsSummary
} // @name TaskMetricsAgent

// CostlyTask is a task which has taken a lot of attention.
type CostlyTask struct {
	TableUID  string    `json:"tableUID"`
	RecordUID string    `json:"recordUID"`
	Title     string    `json:"title"`
	EndedAt   time.Time `json:"endedAt"`
	TaskMetrics
} // @name CostlyTask
