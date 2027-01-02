package db

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestTaskMetrics(t *testing.T) {
	start := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	stages := map[string]TaskStage{
		"queued": TaskStageQueued, "working": TaskStageWorking, "answer": TaskStageAnswer, "review": TaskStageReview, "blocked": TaskStageBlocked, "failed": TaskStageFailed,
		"waiting": TaskStageWaiting, "ended": TaskStageEnded, "none": "",
	}
	// The stages are an hour each, and the last one lasts for two hours.
	for path, want := range map[string]TaskMetrics{
		"working":                     {Duration: 2 * time.Hour},
		"queued working ended":        {Duration: 2 * time.Hour},
		"none working ended":          {Duration: 2 * time.Hour},
		"review":                      {Duration: 2 * time.Hour, Waiting: 2 * time.Hour, Interventions: 1},
		"queued working review ended": {Duration: 3 * time.Hour, Waiting: time.Hour, Interventions: 1},
		"working blocked answer working failed ended":           {Duration: 5 * time.Hour, Waiting: 3 * time.Hour, Interventions: 2},
		"working review working review working review ended":    {Duration: 6 * time.Hour, Waiting: 3 * time.Hour, Interventions: 3, SentBack: 2},
		"working review working ended":                          {Duration: 3 * time.Hour, Waiting: time.Hour, Interventions: 1},
		"working review answer review ended":                    {Duration: 4 * time.Hour, Waiting: 3 * time.Hour, Interventions: 1},
		"working review waiting review ended":                   {Duration: 4 * time.Hour, Waiting: 2 * time.Hour, Interventions: 2},
		"working review ended queued working review ended":      {Duration: 5 * time.Hour, Waiting: 2 * time.Hour, Interventions: 2, SentBack: 1},
		"working ended working":                                 {Duration: 3 * time.Hour},
		"queued working waiting working answer working waiting": {Duration: 8 * time.Hour, Waiting: time.Hour, Interventions: 1},
	} {
		names := strings.Fields(path)
		h := &TaskHistory{Record: &SLRecord{}, Stage: stages[names[len(names)-1]]}
		h.Record.CreatedAt = start
		at := start
		for i := 1; i < len(names); i++ {
			at = at.Add(time.Hour)
			h.Changes = append(h.Changes, TaskStageChange{From: stages[names[i-1]], To: stages[names[i]], At: at})
		}
		assert.Equal(t, want, h.Metrics(at.Add(2*time.Hour)), path)
		endedAt, ended := h.EndedAt()
		assert.Equal(t, h.Stage == TaskStageEnded, ended, path)
		if ended {
			assert.Equal(t, at, endedAt, path)
		}
	}
	for name, changes := range map[string][]TaskStageChange{"imported as ended": nil, "ended without a trace": {{From: TaskStageQueued, To: TaskStageWorking, At: start}}} {
		_, ok := (&TaskHistory{Record: &SLRecord{}, Stage: TaskStageEnded, Changes: changes}).EndedAt()
		assert.False(t, ok, name)
	}
}
