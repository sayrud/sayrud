package db

import (
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckAttention(t *testing.T) {
	yesNo := []AttentionOption{{Title: " Yes "}, {Title: "No", Description: "keep it"}}
	got, err := AttentionInput{Options: yesNo, AskedUserIDs: []int64{2, 1, 2}}.Check()
	require.NoError(t, err)
	assert.Equal(t, AttentionInput{Options: []AttentionOption{{ID: "1", Title: "Yes"}, {ID: "2", Title: "No", Description: "keep it"}}, AskedUserIDs: []int64{2, 1}}, got)

	option := func(id, title string) AttentionOption { return AttentionOption{ID: id, Title: title} }
	for name, input := range map[string]AttentionInput{
		"no options":     {},
		"one option":     {Options: yesNo[:1]},
		"six options":    {Options: lo.Map(strings.Split("abcdef", ""), func(s string, _ int) AttentionOption { return option(s, s) })},
		"no title":       {Options: []AttentionOption{option("a", "A"), option("b", " ")}},
		"long title":     {Options: []AttentionOption{option("a", "A"), option("b", strings.Repeat("b", 101))}},
		"same ID":        {Options: []AttentionOption{option("a", "A"), option("a", "B")}},
		"ID by position": {Options: []AttentionOption{option("2", "A"), option("", "B")}},
		"same title":     {Options: []AttentionOption{option("a", "A"), option("b", "A")}},
		"too many asked": {Options: yesNo, AskedUserIDs: lo.RangeFrom[int64](1, 21)},
		"past deadline":  {Options: yesNo, Deadline: lo.ToPtr(time.Now().Add(-time.Minute))},
	} {
		_, err := input.Check()
		assert.ErrorIs(t, err, ErrInvalidAttention, name)
	}
}

func TestCheckAnswers(t *testing.T) {
	question := AttentionInput{Options: []AttentionOption{{ID: "a", Title: "Plan A"}, {ID: "b", Title: "Plan B"}, {ID: "c", Title: "Plan C"}}}
	check := func(text string, ids ...string) (CommentAnswers, error) {
		return question.CheckAnswers(CommentAnswers{AttentionID: 1, OptionIDs: ids, Text: text})
	}
	got, err := check("ignored", "b", "b")
	require.NoError(t, err)
	assert.Equal(t, CommentAnswers{AttentionID: 1, OptionIDs: []string{"b"}}, got)
	assert.Equal(t, "Plan B", question.AnswerBody(got))
	for name, ids := range map[string][]string{"none": {}, "unknown": {"x"}, "one unknown": {"a", "x"}, "too many": {"a", "b"}} {
		_, err := check("", ids...)
		assert.ErrorIs(t, err, ErrInvalidAnswer, name)
	}

	question.Multiple, question.AllowText = true, true
	got, err = check(" but later ", "c", "a")
	require.NoError(t, err)
	assert.Equal(t, CommentAnswers{AttentionID: 1, OptionIDs: []string{"a", "c"}, Text: "but later"}, got, "in the order of the options")
	assert.Equal(t, "- Plan A\n- Plan C\n\nbut later", question.AnswerBody(got))
	_, err = check(strings.Repeat("a", 5001), "a")
	assert.ErrorIs(t, err, ErrInvalidAnswer)
}
