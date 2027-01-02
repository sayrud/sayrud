package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
)

func TestQuestions(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	viewer := f.member("viewer", db.ProjectRoleViewer)
	viewerToken := f.tokenOf(viewer, allScopes)
	c := f.connect(f.botAll)
	task := c.createRecord(args{f.field.UID: "task"})
	table := f.base + "/tables/" + f.table.UID
	comments := table + "/records/" + task.UID + "/comments"
	send := func(token, method, path string, body, out interface{}, header ...string) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, token, method, path, string(raw), header...)
		if out != nil {
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}), response.Body.String())
		}
		return response.Code, response.Body.String()
	}
	options := []args{{"title": "Plan A"}, {"title": "Plan B", "description": "slower"}}
	ask := func(in args) *collab.Comment {
		t.Helper()
		var posted mcpCommentResult
		c.call("ask_question", lo.Assign(args{"recordUID": task.UID, "question": "Which plan?", "options": options, "idempotencyKey": newKey()}, in), &posted)
		return &posted.Result.Comment
	}

	// The bot asks over MCP, and the viewer answers with a click.
	position := f.read(f.botEvents, "").Data.Next
	question := ask(args{"askedUserIds": []int64{viewer.ID}, "deadline": "2099-01-02T03:04:05Z"})
	assert.Equal(t, []db.AttentionOption{{ID: "1", Title: "Plan A"}, {ID: "2", Title: "Plan B", Description: "slower"}}, question.Attention.Options)
	assert.Equal(t, 2099, question.Attention.Deadline.Year())
	var counts dto.RecordCommentCountsResp
	code, body := send(viewerToken, http.MethodGet, table+"/comment-counts", nil, &counts)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, map[string]*db.RecordAttention{task.UID: {CommentID: question.ID, AskedUserIDs: []int64{viewer.ID}}}, counts.Attentions)
	var record dto.Record
	send(viewerToken, http.MethodGet, table+"/records/"+task.UID, nil, &record)
	assert.Equal(t, question.ID, record.Attention.CommentID)

	answer := func(id int64, options ...string) args {
		return args{"answers": args{"attentionId": id, "optionIds": options}}
	}
	code, body = send(f.token, http.MethodPost, comments, answer(question.ID, "1"), nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, "This question is for others")
	var reply collab.Comment
	header := []string{"Idempotency-Key", newKey()}
	for range 2 {
		code, body = send(viewerToken, http.MethodPost, comments, answer(question.ID, "2"), &reply, header...)
		require.Equal(t, http.StatusOK, code, body)
	}
	assert.Equal(t, "Plan B", reply.Body)
	code, body = send(viewerToken, http.MethodPost, comments, answer(question.ID, "1"), nil)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "viewer has already answered the question")

	var events struct {
		Events []struct {
			Type      string
			Addressed []int64
			Comment   *dto.EventComment
			Attention *dto.EventAttention
		}
	}
	c.call("read_events", args{"after": position, "excludeSelf": true}, &events)
	require.Len(t, events.Events, 2)
	assert.Equal(t, []int64{f.bot.ID}, events.Events[0].Addressed)
	assert.Equal(t, []string{"2"}, events.Events[0].Comment.Answers.OptionIDs)
	assert.Equal(t, "attention.resolved", events.Events[1].Type)
	assert.Equal(t, &dto.EventAttention{Status: "answered", AnswerID: reply.ID}, events.Events[1].Attention)
	assert.Equal(t, []string{"2"}, events.Events[1].Comment.Attention.AnswerOptionIDs)
	var item struct{ Attention *db.CommentAttention }
	c.call("get_timeline_item", args{"recordUID": task.UID, "itemId": fmt.Sprintf("comment:%d", question.ID)}, &item)
	assert.Equal(t, db.AttentionAnswered, item.Attention.Status)
	var timeline struct {
		Items []struct{ Comment *dto.TimelineCommentInfo }
	}
	c.call("get_record_timeline", args{"recordUID": task.UID}, &timeline)
	assert.Equal(t, question.ID, timeline.Items[0].Comment.Answers.AttentionID)
	assert.Equal(t, reply.ID, timeline.Items[1].Comment.Attention.AnswerID)

	// Closing over MCP and REST.
	question = ask(nil)
	var closed mcpCommentResult
	c.call("close_question", args{"recordUID": task.UID, "questionId": question.ID, "idempotencyKey": newKey()}, &closed)
	assert.Equal(t, db.AttentionWithdrawn, closed.Result.Attention.Status)
	code, body = send(viewerToken, http.MethodPost, comments, answer(question.ID, "1"), nil)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "The question has been closed")
	question = ask(nil)
	code, body = send(f.token, http.MethodPost, comments, args{"body": "ask me tomorrow", "replyToId": question.ID}, &reply)
	require.Equal(t, http.StatusOK, code, body)
	resolve := fmt.Sprintf("%s/%d/resolve", comments, question.ID)
	code, body = send(f.token, http.MethodPost, resolve, args{}, nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, "Only the one who asked the question can close it")
	var resolved collab.Comment
	code, body = send(f.botAll, http.MethodPost, resolve, args{"answerId": reply.ID}, &resolved)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, db.AttentionAnswered, resolved.Attention.Status)
	assert.Equal(t, f.owner.ID, resolved.Attention.ResolvedBy.UserID)

	question = ask(args{"multiple": true, "allowText": true})
	for name, tc := range map[string]struct {
		token  string
		in     args
		status int
	}{
		"a person asks":           {f.token, args{"kind": "attention", "body": "x", "attention": args{"options": options}}, http.StatusForbidden},
		"no options":              {f.botAll, args{"kind": "attention", "body": "x"}, http.StatusBadRequest},
		"options of a comment":    {f.botAll, args{"body": "x", "attention": args{"options": options}}, http.StatusBadRequest},
		"a question as a reply":   {f.botAll, args{"kind": "attention", "body": "x", "replyToId": question.ID, "attention": args{"options": options}}, http.StatusBadRequest},
		"an answer elsewhere":     {f.token, lo.Assign(answer(question.ID, "1"), args{"replyToId": reply.ID}), http.StatusBadRequest},
		"an answer as a report":   {f.botAll, lo.Assign(answer(question.ID, "1"), args{"kind": "report", "report": args{"status": "ready"}}), http.StatusBadRequest},
		"an unknown option":       {f.token, answer(question.ID, "3"), http.StatusBadRequest},
		"no option":               {f.token, answer(question.ID), http.StatusBadRequest},
		"an unknown question":     {f.token, answer(99999, "1"), http.StatusNotFound},
		"a comment without text":  {f.token, args{"body": " "}, http.StatusBadRequest},
		"an answer to a comment":  {f.token, answer(reply.ID, "1"), http.StatusNotFound},
		"the bot answers itself":  {f.botAll, answer(question.ID, "1"), http.StatusForbidden},
		"a question of no change": {viewerToken, args{"kind": "attention", "body": "x", "attention": args{"options": options}}, http.StatusForbidden},
	} {
		code, body := send(tc.token, http.MethodPost, comments, tc.in, nil)
		assert.Equal(t, tc.status, code, "%s: %s", name, body)
	}
	code, _ = send(f.botAll, http.MethodPut, fmt.Sprintf("%s/%d", comments, question.ID), args{"body": "edited"}, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, c.fail("ask_question", args{"recordUID": task.UID, "question": "x", "options": options, "deadline": "tomorrow", "idempotencyKey": newKey()}), `deadline "tomorrow" is not an RFC 3339 time`)
	assert.Contains(t, c.fail("ask_question", args{"recordUID": task.UID, "question": "x", "options": options[:1], "idempotencyKey": newKey()}), "2 to 5 options are needed")
	stored, err := db.SLRecords.GetByUID(ctx, f.table.ID, task.UID)
	require.NoError(t, err)
	assert.Equal(t, question.ID, stored.Attention.CommentID, "the question is still pending")
}
