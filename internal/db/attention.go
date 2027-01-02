package db

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
)

// Limits of the questions.
const (
	minAttentionOptions           = 2
	maxAttentionOptions           = 5
	maxAttentionOptionTitle       = 100
	maxAttentionOptionDescription = 300
	maxAttentionOptionID          = 32
	maxAttentionAsked             = 20
	maxAnswerText                 = 5000
)

// AttentionStatus is the state of a question, which only changes from pending to another one.
type AttentionStatus string

const (
	AttentionPending  AttentionStatus = "pending"
	AttentionAnswered AttentionStatus = "answered"
	// AttentionWithdrawn means the question no longer needs an answer, and AttentionReplaced a newer one of the record has been asked.
	AttentionWithdrawn AttentionStatus = "withdrawn"
	AttentionReplaced  AttentionStatus = "replaced"
)

// AttentionOption is an answer to choose.
type AttentionOption struct {
	// ID is unique in the question, the position from 1 if not given.
	ID string `json:"id"`
	// Title is the answer label shown to the user.
	Title string `json:"title"`
	// Description tells more about the option.
	Description string `json:"description,omitempty"`
} // @name AttentionOption

// AttentionInput is a question to ask, whose text is the body of the comment.
type AttentionInput struct {
	// Options are 2 to 5 answers to choose from.
	Options []AttentionOption `json:"options"`
	// Multiple allows more than one option.
	Multiple bool `json:"multiple,omitempty"`
	// AllowText allows a text besides the options.
	AllowText bool `json:"allowText,omitempty"`
	// AskedUserIDs are the members who can answer, empty for anyone who can comment.
	AskedUserIDs []int64 `json:"askedUserIds,omitempty"`
	// Deadline is when the answer is needed. It is shown to the members, who can still answer after it.
	Deadline *time.Time `json:"deadline,omitempty"`
} // @name AttentionInput

// CommentAttention is a question with its state.
type CommentAttention struct {
	// AttentionInput holds the answer choices, restrictions, and deadline of the question.
	AttentionInput
	// Status is pending until the question is answered, withdrawn or replaced by a newer one.
	Status AttentionStatus `json:"status" swaggertype:"string" enums:"pending,answered,withdrawn,replaced"`
	// ResolvedBy is who answered or closed the question.
	ResolvedBy *SLRecordWriter `json:"resolvedBy,omitempty"`
	// ResolvedAt records when the question was answered or closed.
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	// AnswerID identifies the reply that answered the question.
	AnswerID int64 `json:"answerId,omitempty"`
	// AnswerOptionIDs are the selected options, empty for a text-only answer.
	AnswerOptionIDs []string `json:"answerOptionIds,omitempty"`
} // @name CommentAttention

// CommentAnswers is the answer of a reply to a question.
type CommentAnswers struct {
	// AttentionID is the comment ID of the question.
	AttentionID int64 `json:"attentionId"`
	// OptionIDs are the options chosen, exactly one unless the question allows more.
	OptionIDs []string `json:"optionIds"`
	// Text is what the options do not tell, ignored if the question does not allow it.
	Text string `json:"text,omitempty"`
} // @name CommentAnswers

// RecordAttention is the pending question of a record.
type RecordAttention struct {
	// CommentID is the comment ID of the question.
	CommentID int64 `json:"commentId"`
	// AskedUserIDs are the members who can answer, empty for anyone who can comment.
	AskedUserIDs []int64 `json:"askedUserIds"`
} // @name RecordAttention

var (
	// ErrInvalidAttention means the options, the asked users or the deadline of a question are not valid.
	ErrInvalidAttention = errors.New("invalid question")
	// ErrInvalidAnswer means the options chosen are not the ones of the question, or are too many or too few.
	ErrInvalidAnswer = errors.New("invalid answer")
)

// Check returns the question with the IDs of its options, or ErrInvalidAttention. The asked users are checked against the project by the caller.
func (a AttentionInput) Check() (AttentionInput, error) {
	if len(a.Options) < minAttentionOptions || len(a.Options) > maxAttentionOptions {
		return a, errors.Wrapf(ErrInvalidAttention, "%d to %d options are needed", minAttentionOptions, maxAttentionOptions)
	}
	options := make([]AttentionOption, 0, len(a.Options))
	for i, o := range a.Options {
		o.ID, o.Title, o.Description = strings.TrimSpace(o.ID), strings.Join(strings.Fields(o.Title), " "), strings.TrimSpace(o.Description)
		if o.ID == "" {
			o.ID = strconv.Itoa(i + 1)
		}
		if o.Title == "" || utf8.RuneCountInString(o.Title) > maxAttentionOptionTitle || utf8.RuneCountInString(o.Description) > maxAttentionOptionDescription || len(o.ID) > maxAttentionOptionID {
			return a, errors.Wrapf(ErrInvalidAttention, "option %d: a title is needed, and it is too long over %d characters", i+1, maxAttentionOptionTitle)
		}
		options = append(options, o)
	}
	if len(lo.UniqBy(options, func(o AttentionOption) string { return o.ID })) < len(options) || len(lo.UniqBy(options, func(o AttentionOption) string { return o.Title })) < len(options) {
		return a, errors.Wrap(ErrInvalidAttention, "the options are not unique")
	}
	a.Options, a.AskedUserIDs = options, lo.Uniq(a.AskedUserIDs)
	if len(a.AskedUserIDs) > maxAttentionAsked {
		return a, errors.Wrapf(ErrInvalidAttention, "more than %d members are asked", maxAttentionAsked)
	}
	if a.Deadline != nil && a.Deadline.Before(time.Now()) {
		return a, errors.Wrap(ErrInvalidAttention, "the deadline has passed")
	}
	return a, nil
}

// CheckAnswers returns the answer in the order of the options, or ErrInvalidAnswer.
func (a AttentionInput) CheckAnswers(answers CommentAnswers) (CommentAnswers, error) {
	chosen := lo.Uniq(answers.OptionIDs)
	answers.OptionIDs = lo.FilterMap(a.Options, func(o AttentionOption, _ int) (string, bool) { return o.ID, slices.Contains(chosen, o.ID) })
	if len(answers.OptionIDs) != len(chosen) || len(chosen) == 0 || (len(chosen) > 1 && !a.Multiple) {
		return answers, ErrInvalidAnswer
	}
	if answers.Text = strings.TrimSpace(answers.Text); !a.AllowText {
		answers.Text = ""
	}
	if utf8.RuneCountInString(answers.Text) > maxAnswerText {
		return answers, errors.Wrapf(ErrInvalidAnswer, "the text exceeds %d characters", maxAnswerText)
	}
	return answers, nil
}

// AnswerBody returns the answer as the Markdown text of its comment: the titles of the options, then the text.
func (a AttentionInput) AnswerBody(answers CommentAnswers) string {
	titles := lo.FilterMap(a.Options, func(o AttentionOption, _ int) (string, bool) {
		return o.Title, slices.Contains(answers.OptionIDs, o.ID)
	})
	body := strings.Join(titles, "\n")
	if a.Multiple {
		body = "- " + strings.Join(titles, "\n- ")
	}
	if answers.Text != "" {
		body += "\n\n" + answers.Text
	}
	return body
}
