package db

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixture is shared with the frontend, whose table template creates the fields and the options.
func TestAgentTaskFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/agent_task.json")
	require.NoError(t, err)
	var fixture struct {
		Roles    map[FieldRole]SLFieldType  `json:"roles"`
		Stages   []TaskStage                `json:"stages"`
		Reports  map[ReportStatus]TaskStage `json:"reports"`
		Outcomes map[TaskOutcome]string     `json:"outcomes"`
	}
	require.NoError(t, json.Unmarshal(raw, &fixture))
	assert.Equal(t, fieldRoleTypes, fixture.Roles)
	assert.Equal(t, []TaskStage{TaskStageQueued, TaskStageWorking, TaskStageAnswer, TaskStageReview, TaskStageBlocked, TaskStageFailed, TaskStageWaiting, TaskStageEnded}, fixture.Stages)
	assert.Equal(t, reportStages, fixture.Reports)
	assert.Equal(t, taskOutcomeOptions, fixture.Outcomes)
}

func TestCheckReport(t *testing.T) {
	for _, r := range []CommentReport{
		{Status: ReportProgress},
		{Status: ReportEnded, Outcome: TaskOutcomeMerged},
	} {
		got, err := r.Check()
		require.NoError(t, err)
		assert.Equal(t, r, got)
	}
	got, err := CommentReport{Status: ReportEnded}.Check()
	require.NoError(t, err)
	assert.Equal(t, TaskOutcomeCompleted, got.Outcome)
	for _, r := range []CommentReport{
		{},
		{Status: "done"},
		{Status: ReportEnded, Outcome: "won"},
		{Status: ReportReady, Outcome: TaskOutcomeCompleted},
		{Status: ReportReady, Outcome: "won"},
	} {
		_, err := r.Check()
		assert.ErrorIs(t, err, ErrInvalidReport, "%+v", r)
	}
}

func TestFieldRoles(t *testing.T) {
	assert.NoError(t, CheckFieldRole("", AttachmentFieldType))
	assert.NoError(t, CheckFieldRole(FieldRoleStage, SingleSelectFieldType))
	assert.ErrorIs(t, CheckFieldRole(FieldRoleStage, TextFieldType), ErrInvalidFieldRole)
	assert.ErrorIs(t, CheckFieldRole("boss", MemberFieldType), ErrInvalidFieldRole)

	fields := SLFieldList{
		{UID: "a", Type: TextFieldType},
		{UID: "b", Type: TextFieldType, Role: FieldRoleStage},
		{UID: "c", Type: SingleSelectFieldType, Role: FieldRoleStage},
		{UID: "d", Type: SingleSelectFieldType, Role: FieldRoleStage},
	}
	assert.Equal(t, "c", fields.ByRole(FieldRoleStage).UID, "the fields converted to other types no longer play their roles")
	assert.Nil(t, fields.ByRole(FieldRoleOutcome))
}
