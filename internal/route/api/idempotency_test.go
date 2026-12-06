package api

import (
	stdcontext "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/middleware"
)

// sendWithKey sends the JSON body as the user with the Idempotency-Key, path is relative to the table.
func (f *commentFixture) sendWithKey(user, method, path, key, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-User", user)
	request.Header.Set(middleware.IdempotencyKeyHeader, key)
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func (f *commentFixture) recordCount() int64 {
	var n int64
	require.NoError(f.t, f.db.Model(&db.SLRecord{}).Where("sl_table_id = ?", f.table.ID).Count(&n).Error)
	return n
}

func TestIdempotentRecordWrites(t *testing.T) {
	f := newCommentFixture(t)
	ctx := stdcontext.Background()
	assertReplayed := func(first, second *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, first.Code, second.Code)
		assert.Empty(t, first.Header().Get(middleware.IdempotentReplayedHeader))
		assert.Equal(t, "true", second.Header().Get(middleware.IdempotentReplayedHeader))
		assert.Equal(t, first.Body.String(), second.Body.String())
	}

	t.Run("create", func(t *testing.T) {
		before := f.recordCount()
		body := `{"data":{"` + f.field.UID + `":"agent"}}`
		first := f.sendWithKey("bot", http.MethodPost, "/records", "create-1", body)
		require.Equal(t, http.StatusOK, first.Code, first.Body.String())
		assertReplayed(first, f.sendWithKey("bot", http.MethodPost, "/records", "create-1", body))
		assert.Equal(t, before+1, f.recordCount())

		var created struct{ Data dto.Record }
		require.NoError(t, json.Unmarshal(first.Body.Bytes(), &created))
		assert.Equal(t, "agent", created.Data.Data[f.field.UID], "form.Bind reads the body read for the digest")

		assert.Equal(t, http.StatusUnprocessableEntity, f.sendWithKey("bot", http.MethodPost, "/records", "create-1", `{"data":{}}`).Code)
		assert.Equal(t, http.StatusUnprocessableEntity, f.sendWithKey("bot", http.MethodPost, "/records/batch", "create-1", body).Code)
		require.Equal(t, http.StatusOK, f.sendWithKey("editor", http.MethodPost, "/records", "create-1", body).Code, "the keys of other users are separate")
		require.Equal(t, http.StatusOK, f.sendWithKey("bot", http.MethodPost, "/records", "create-2", body).Code, "another key writes the same content again")
		assert.Equal(t, before+3, f.recordCount())
	})

	t.Run("batch", func(t *testing.T) {
		before := f.recordCount()
		body := `{"data":[{"` + f.field.UID + `":"x"},{"` + f.field.UID + `":"y"}]}`
		first := f.sendWithKey("bot", http.MethodPost, "/records/batch", "batch-1", body)
		require.Equal(t, http.StatusOK, first.Code, first.Body.String())
		assertReplayed(first, f.sendWithKey("bot", http.MethodPost, "/records/batch", "batch-1", body))
		assert.Equal(t, before+2, f.recordCount())
	})

	t.Run("update", func(t *testing.T) {
		path := "/records/" + f.record.UID
		body := `{"data":{"` + f.field.UID + `":"done"}}`
		first := f.sendWithKey("bot", http.MethodPut, path, "update-1", body)
		require.Equal(t, http.StatusNoContent, first.Code, first.Body.String())
		assertReplayed(first, f.sendWithKey("bot", http.MethodPut, path, "update-1", body))
		rows, err := db.SLRecordChanges.ListByRecord(ctx, f.record.ID, 0, 100)
		require.NoError(t, err)
		assert.Len(t, lo.Filter(rows, func(r *db.SLRecordChange, _ int) bool { return r.Kind == db.SLRecordChangeUpdated }), 1, "the replay does not write again")
	})

	t.Run("bad request is replayed", func(t *testing.T) {
		body := `{"data":{"fldmissing":"x"}}`
		first := f.sendWithKey("bot", http.MethodPost, "/records", "bad-1", body)
		require.Equal(t, http.StatusBadRequest, first.Code)
		assertReplayed(first, f.sendWithKey("bot", http.MethodPost, "/records", "bad-1", body))
	})

}

func TestIdempotentComments(t *testing.T) {
	f := newCommentFixture(t)
	body := `{"body":"progress report"}`
	first := f.sendWithKey("bot", http.MethodPost, "/records/"+f.record.UID+"/comments", "comment-1", body)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	second := f.sendWithKey("bot", http.MethodPost, "/records/"+f.record.UID+"/comments", "comment-1", body)
	require.Equal(t, http.StatusOK, second.Code)
	assert.Equal(t, "true", second.Header().Get(middleware.IdempotentReplayedHeader))
	assert.Equal(t, first.Body.String(), second.Body.String())
	assert.Equal(t, int64(1), f.commentCount())

	var created struct{ Data collab.Comment }
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &created))
	assert.Equal(t, "progress report", created.Data.Body)

	assert.Equal(t, http.StatusUnprocessableEntity, f.sendWithKey("bot", http.MethodPost, "/records/"+f.record.UID+"/comments", "comment-1", `{"body":"edited"}`).Code)
	require.Equal(t, http.StatusOK, f.sendWithKey("viewer", http.MethodPost, "/records/"+f.record.UID+"/comments", "comment-1", body).Code)
	assert.Equal(t, int64(2), f.commentCount())

	var plain collab.Comment
	require.Equal(t, http.StatusOK, f.do("bot", http.MethodPost, "/comments", map[string]interface{}{"body": "progress report"}, &plain))
	require.Equal(t, http.StatusOK, f.do("bot", http.MethodPost, "/comments", map[string]interface{}{"body": "progress report"}, &plain))
	assert.Equal(t, int64(4), f.commentCount(), "the requests without the header write every time")
}
