package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/redis"
)

type tokenRoutesAttempts struct {
	redis.AuthAttemptsStore
}

func (tokenRoutesAttempts) CheckToken(context.Context, string) error {
	return nil
}

func (tokenRoutesAttempts) CountTokenFailure(context.Context, string) error {
	return nil
}

func tokenRoutesTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	open := func(dsn string) (*gorm.DB, error) {
		return gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	}
	admin, err := open("")
	require.NoError(t, err)
	schema := "test_" + strings.ToLower(randstr.String(10))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	gormDB, err := open("search_path=" + schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := gormDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, gormDB.AutoMigrate(
		&db.User{}, &db.UserSession{}, &db.AccessToken{}, &db.IdempotencyKey{}, &db.Setting{}, &db.AuthProvider{}, &db.UserIdentity{},
		&db.Project{}, &db.ProjectMember{},
		&db.SLTable{}, &db.SLField{}, &db.SLRecord{}, &db.SLView{}, &db.SLChangeset{}, &db.SLRecordChange{}, &db.SLRecordComment{},
		&db.CustomFieldShortcut{}, &db.SLShortcutJob{}, &db.SLImport{}, &db.ProjectEventStream{}, &db.ProjectEvent{}, &db.Notification{}, &db.Webhook{}, &db.WebhookDelivery{},
		&db.File{},
		&db.Workflow{}, &db.WorkflowRevision{}, &db.WorkflowRun{}, &db.WorkflowJob{}, &db.WorkflowKey{}, &db.Credential{}, &db.CredentialUse{}, &db.WorkflowPlugin{},
	))

	users, sessions, tokens, keys, projects, members := db.Users, db.UserSessions, db.AccessTokens, db.IdempotencyKeys, db.Projects, db.ProjectMembers
	tables, fields, records, comments, workflows, workflowKeys := db.SLTables, db.SLFields, db.SLRecords, db.SLRecordComments, db.Workflows, db.WorkflowKeys
	credentials := db.Credentials
	attempts := redis.AuthAttempts
	t.Cleanup(func() {
		db.Users, db.UserSessions, db.AccessTokens, db.IdempotencyKeys, db.Projects, db.ProjectMembers = users, sessions, tokens, keys, projects, members
		db.SLTables, db.SLFields, db.SLRecords, db.SLRecordComments, db.Workflows, db.WorkflowKeys = tables, fields, records, comments, workflows, workflowKeys
		db.Credentials = credentials
		redis.AuthAttempts = attempts
	})
	db.SetDatabaseStore(gormDB)
	redis.AuthAttempts = tokenRoutesAttempts{}
	return gormDB
}

// tokenRoutesFixture is the owner of two projects with a session and a write token, and a manager to transfer a project to.
type tokenRoutesFixture struct {
	t        *testing.T
	db       *gorm.DB
	router   http.Handler
	session  string
	token    string
	owner    *db.User
	manager  *db.User
	projects []*db.Project
	workflow *db.Workflow
}

func newTokenRoutesFixture(t *testing.T) *tokenRoutesFixture {
	ctx := context.Background()
	f := &tokenRoutesFixture{t: t, db: tokenRoutesTestDB(t)}
	var err error
	f.owner, err = db.Users.Create(ctx, db.CreateUserOptions{Email: "owner@example.com", UserName: "owner"})
	require.NoError(t, err)
	f.manager, err = db.Users.Create(ctx, db.CreateUserOptions{Email: "manager@example.com", UserName: "manager"})
	require.NoError(t, err)
	f.session, err = db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: f.owner.ID, TTL: time.Hour})
	require.NoError(t, err)
	_, f.token, err = db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{
		UserID: f.owner.ID, Name: "agent", Scopes: []db.AccessTokenScope{db.AccessTokenScopeRead, db.AccessTokenScopeWrite},
	})
	require.NoError(t, err)
	for _, name := range []string{"Transfer", "Delete"} {
		project, err := db.Projects.Create(ctx, db.CreateProjectOptions{OwnerUserID: f.owner.ID, Name: name})
		require.NoError(t, err)
		require.NoError(t, db.ProjectMembers.Set(ctx, project.ID, f.manager.ID, db.ProjectRoleManager))
		f.projects = append(f.projects, project)
	}
	f.workflow, err = db.Workflows.Create(ctx, db.CreateWorkflowOptions{ProjectID: f.projects[0].ID, Name: "Flow", Draft: []byte(`{}`), UserID: f.owner.ID})
	require.NoError(t, err)
	f.router = New(Options{DB: f.db})
	return f
}

// send requests with the session cookie, or the access token if token is true.
func (f *tokenRoutesFixture) send(token bool, method, path string, body string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token {
		request.Header.Set("Authorization", "Bearer "+f.token)
	} else {
		request.AddCookie(&http.Cookie{Name: "sayrud_session", Value: f.session})
	}
	for i := 0; i+1 < len(header); i += 2 {
		request.Header.Set(header[i], header[i+1])
	}
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func TestOwnerRoutesRejectAccessTokens(t *testing.T) {
	f := newTokenRoutesFixture(t)
	ctx := context.Background()
	key, _, err := db.WorkflowKeys.Create(ctx, f.workflow.ID, "existing", f.owner.ID)
	require.NoError(t, err)
	credential, err := db.Credentials.Create(ctx, db.CreateCredentialOptions{ProjectID: f.projects[0].ID, Type: "smtp", Name: "Mail", Data: []byte(`{}`), UserID: f.owner.ID})
	require.NoError(t, err)
	transfer, remove := "/_/projects/"+f.projects[0].UID, "/_/projects/"+f.projects[1].UID
	keys := transfer + "/workflows/" + f.workflow.UID + "/keys"
	message := func(response *httptest.ResponseRecorder) string {
		var body struct{ Msg string }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		return body.Msg
	}
	notAllowed := message(f.send(true, http.MethodGet, "/_/auth/sessions", ""))
	require.NotEmpty(t, notAllowed)

	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodDelete, remove, ""},
		{http.MethodPut, transfer + "/owner", `{"userID":` + strconv.FormatInt(f.manager.ID, 10) + `}`},
		{http.MethodPost, keys, `{"name":"agent"}`},
		{http.MethodDelete, keys + "/" + strconv.FormatInt(key.ID, 10), ""},
		{http.MethodPost, transfer + "/credentials", `{}`},
		{http.MethodPost, transfer + "/credentials/test", `{}`},
		{http.MethodPut, transfer + "/credentials/" + credential.UID, `{}`},
		{http.MethodDelete, transfer + "/credentials/" + credential.UID, ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			response := f.send(true, tc.method, tc.path, tc.body)
			require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			assert.Equal(t, notAllowed, message(response))
		})
	}

	// The token still reads and writes the project otherwise.
	assert.Equal(t, http.StatusOK, f.send(true, http.MethodGet, transfer, "").Code)
	assert.Equal(t, http.StatusOK, f.send(true, http.MethodGet, keys, "").Code, "listing the keys shows no secret")
	assert.Equal(t, http.StatusOK, f.send(true, http.MethodGet, transfer+"/credentials", "").Code, "reading the credentials shows no secret")

	// The session passes to the handlers.
	created := f.send(false, http.MethodPost, keys, `{"name":"agent"}`)
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	assert.Equal(t, http.StatusNoContent, f.send(false, http.MethodDelete, keys+"/"+strconv.FormatInt(key.ID, 10), "").Code)
	assert.Equal(t, http.StatusBadRequest, f.send(false, http.MethodPost, transfer+"/credentials", `{}`).Code)
	assert.Equal(t, http.StatusBadRequest, f.send(false, http.MethodPost, transfer+"/credentials/test", `{}`).Code)
	assert.Equal(t, http.StatusBadRequest, f.send(false, http.MethodPut, transfer+"/credentials/"+credential.UID, `{}`).Code)
	assert.Equal(t, http.StatusNoContent, f.send(false, http.MethodDelete, transfer+"/credentials/"+credential.UID, "").Code)
	assert.Equal(t, http.StatusNoContent, f.send(false, http.MethodDelete, remove, "").Code)
	assert.Equal(t, http.StatusNoContent, f.send(false, http.MethodPut, transfer+"/owner", `{"userID":`+strconv.FormatInt(f.manager.ID, 10)+`}`).Code)
	project, err := db.Projects.GetByID(ctx, f.projects[0].ID)
	require.NoError(t, err)
	assert.Equal(t, f.manager.ID, project.OwnerUserID)
}

func TestBotTokenIdempotentWrites(t *testing.T) {
	f := newTokenRoutesFixture(t)
	ctx := context.Background()
	bot, err := db.Users.CreateBot(ctx, "agent", f.owner.ID)
	require.NoError(t, err)
	project := f.projects[0]
	require.NoError(t, db.ProjectMembers.Set(ctx, project.ID, bot.ID, db.ProjectRoleEditor))
	_, f.token, err = db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{
		UserID: bot.ID, Name: "agent", Scopes: []db.AccessTokenScope{db.AccessTokenScopeRead, db.AccessTokenScopeWrite},
	})
	require.NoError(t, err)
	table, err := db.SLTables.Create(ctx, project.ID, db.CreateSLTableOptions{Name: "Tasks"})
	require.NoError(t, err)
	field, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: table.ID, Label: "Title", Type: db.TextFieldType})
	require.NoError(t, err)
	base := "/_/projects/" + project.UID + "/tables/" + table.UID

	body := `{"data":{"` + field.UID + `":"from agent"}}`
	first := f.send(true, http.MethodPost, base+"/records", body, "Idempotency-Key", "run-1-record")
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	second := f.send(true, http.MethodPost, base+"/records", body, "Idempotency-Key", "run-1-record")
	require.Equal(t, http.StatusOK, second.Code)
	assert.Equal(t, "true", second.Header().Get("Idempotent-Replayed"))
	assert.Equal(t, first.Body.String(), second.Body.String())
	var count int64
	require.NoError(t, f.db.Model(&db.SLRecord{}).Where("sl_table_id = ?", table.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	var created struct {
		Data struct{ UID string }
	}
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &created))
	comments := base + "/records/" + created.Data.UID + "/comments"
	for i := 0; i < 2; i++ {
		response := f.send(true, http.MethodPost, comments, `{"body":"done"}`, "Idempotency-Key", "run-1-comment")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	record, err := db.SLRecords.GetByUID(ctx, created.Data.UID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), record.CommentCount)

	assert.Equal(t, http.StatusBadRequest, f.send(true, http.MethodPost, comments, `{"body":"done"}`, "Idempotency-Key", "bad key").Code)
	assert.Equal(t, http.StatusUnprocessableEntity, f.send(true, http.MethodPost, comments, `{"body":"again"}`, "Idempotency-Key", "run-1-comment").Code)
}
