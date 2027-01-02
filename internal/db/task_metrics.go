package db

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
)

// PersonStages are the stages in which a task waits for a person.
var PersonStages = []TaskStage{TaskStageAnswer, TaskStageReview, TaskStageBlocked, TaskStageFailed}

// TaskHistory is an agent task with the changes of its stage.
type TaskHistory struct {
	// Record is the task whose stage changes are tracked.
	Record *SLRecord
	// Stage is the current stage.
	Stage TaskStage
	// Changes are the changes of the stage in order.
	Changes []TaskStageChange
}

// TaskStageChange is a change of the stage of a task.
type TaskStageChange struct {
	From, To TaskStage
	At       time.Time
}

// TaskMetrics tell how much attention a task has taken.
type TaskMetrics struct {
	// Duration is the time until the task ended, or until now, without the time between its end and its resumption.
	Duration time.Duration
	// Waiting is the total time spent in stages that require a person.
	Waiting time.Duration
	// Interventions is the number of distinct periods of waiting for a person. Consecutive waiting stages count once.
	Interventions int
	// SentBack is how many times the task was worked on again and submitted again after a review.
	SentBack int
}

// EndedAt returns when the task ended the last time, or false if it has not ended or this is not known.
func (h *TaskHistory) EndedAt() (time.Time, bool) {
	if len(h.Changes) == 0 || h.Stage != TaskStageEnded {
		return time.Time{}, false
	}
	last := h.Changes[len(h.Changes)-1]
	return last.At, last.To == TaskStageEnded
}

// Metrics returns the metrics of the task at the time.
func (h *TaskHistory) Metrics(now time.Time) TaskMetrics {
	stage, since := h.Stage, h.Record.CreatedAt
	if len(h.Changes) > 0 {
		stage = h.Changes[0].From
	}
	var m TaskMetrics
	reviewed, reworked, waited := false, false, false
	enter := func(next TaskStage) {
		waiting := slices.Contains(PersonStages, next)
		if waiting && !waited {
			m.Interventions++
		}
		waited = waiting
		switch next {
		case TaskStageReview:
			if reviewed && reworked {
				m.SentBack++
			}
			reviewed, reworked = true, false
		case TaskStageQueued, TaskStageWorking:
			reworked = true
		}
	}
	leave := func(at time.Time) {
		spent := max(at.Sub(since), 0)
		if stage != TaskStageEnded {
			m.Duration += spent
		}
		if slices.Contains(PersonStages, stage) {
			m.Waiting += spent
		}
	}
	enter(stage)
	for _, c := range h.Changes {
		leave(c.At)
		stage, since = c.To, c.At
		enter(stage)
	}
	leave(now)
	return m
}

func (db *slRecordChanges) GetTask(ctx context.Context, record *SLRecord, stageUID string) (*TaskHistory, error) {
	tasks, err := db.taskHistories(ctx, []*SLRecord{record}, stageUID)
	if err != nil {
		return nil, err
	}
	return tasks[0], nil
}

func (db *slRecordChanges) ListEndedTasks(ctx context.Context, slTableID int64, stageUID string, since time.Time) ([]*TaskHistory, error) {
	var records []*SLRecord
	if err := db.WithContext(ctx).Where("sl_table_id = ? AND data ->> ? = ?", slTableID, stageUID, TaskStageEnded).
		Where(`EXISTS (SELECT 1 FROM sl_record_changes c WHERE c.sl_record_id = sl_records.id AND c.field_uid = ? AND c.new_value = to_jsonb(CAST(? AS text)) AND c.created_at >= ?)`,
			stageUID, TaskStageEnded, since).
		Order("id ASC").Find(&records).Error; err != nil {
		return nil, errors.Wrap(err, "find records")
	}
	tasks, err := db.taskHistories(ctx, records, stageUID)
	if err != nil {
		return nil, err
	}
	return lo.Filter(tasks, func(h *TaskHistory, _ int) bool { _, ok := h.EndedAt(); return ok }), nil
}

// taskHistories returns the tasks with their changes in the order of the records.
func (db *slRecordChanges) taskHistories(ctx context.Context, records []*SLRecord, stageUID string) ([]*TaskHistory, error) {
	changes := map[int64][]TaskStageChange{}
	for _, chunk := range lo.Chunk(records, 1000) {
		var rows []*SLRecordChange
		if err := db.WithContext(ctx).Select("sl_record_id", "old_value", "new_value", "created_at").
			Where("sl_record_id IN ? AND field_uid = ? AND kind = ?", lo.Map(chunk, func(r *SLRecord, _ int) int64 { return r.ID }), stageUID, SLRecordChangeUpdated).
			Order("id ASC").Find(&rows).Error; err != nil {
			return nil, errors.Wrap(err, "find changes")
		}
		for _, row := range rows {
			changes[row.SLRecordID] = append(changes[row.SLRecordID], TaskStageChange{From: stageValue(row.OldValue), To: stageValue(row.NewValue), At: row.CreatedAt})
		}
	}
	return lo.Map(records, func(r *SLRecord, _ int) *TaskHistory {
		data := map[string]json.RawMessage{}
		_ = json.Unmarshal(r.Data, &data)
		return &TaskHistory{Record: r, Stage: stageValue(data[stageUID]), Changes: changes[r.ID]}
	}), nil
}

func stageValue(raw []byte) TaskStage {
	var stage TaskStage
	_ = json.Unmarshal(raw, &stage)
	return stage
}
