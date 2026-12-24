package api

import (
	stdcontext "context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/redis"
	"github.com/wuhan005/sayrud/internal/workflow"
)

const (
	// credentialUsePageSize is the number of the uses of a page.
	credentialUsePageSize = 20
	// maxAuditedURL is the length of the address kept.
	maxAuditedURL = 2000
)

// errCredentialNotAllowed means the bot is not one of those which can use the credential.
var errCredentialNotAllowed = i18n.Errorf("credential::not_allowed")

// credentialTask is the task which a request is sent for.
type credentialTask struct {
	table  *db.SLTable
	record *db.SLRecord
}

// prepareCredentialRequest checks that the user may send the request with the credential, and returns the function sending and recording it.
// The errors are *i18n.Error, nothing has been sent then.
func prepareCredentialRequest(ctx stdcontext.Context, user *db.User, project *db.Project, task credentialTask, c *db.Credential, in workflow.ProxyRequest) (func(ctx stdcontext.Context) (*workflow.ProxyResponse, error), error) {
	if c.Type != workflow.CredentialTypeHTTP {
		return nil, i18n.Errorf("credential::not_for_requests")
	}
	credential, err := workflow.OpenHTTPCredential(c)
	if err != nil {
		return nil, err
	}
	if !user.IsBot() || !slices.Contains(credential.Bots, user.ID) {
		return nil, errCredentialNotAllowed
	}
	proxy := &workflow.Proxy{Settings: db.Settings}
	req, err := proxy.Prepare(ctx, credential, in)
	if err != nil {
		return nil, err
	}
	return func(ctx stdcontext.Context) (*workflow.ProxyResponse, error) {
		use := &db.CredentialUse{
			ProjectID: project.ID, CredentialID: c.ID, UserID: user.ID, TableUID: task.table.UID, RecordUID: task.record.UID, Method: req.Method, URL: auditedURL(req.URL),
		}
		// Without a trace nothing is sent.
		if err := db.CredentialUses.Create(ctx, use); err != nil {
			return nil, errors.Wrap(err, "record use")
		}
		start := time.Now()
		response := proxy.Send(credential, req.WithContext(ctx))
		if err := db.CredentialUses.Finish(stdcontext.WithoutCancel(ctx), use.ID, response.Status, response.Error, time.Since(start)); err != nil {
			logrus.WithContext(ctx).WithError(err).WithField("useID", use.ID).Error("Failed to record the result of a credential use")
		}
		return response, nil
	}, nil
}

// auditedURL returns the address without the values of the query, which may be as private as the body.
func auditedURL(u *url.URL) string {
	shown := *u
	shown.RawQuery = url.Values(lo.MapValues(shown.Query(), func([]string, string) []string { return []string{""} })).Encode()
	text := shown.String()
	return text[:min(len(text), maxAuditedURL)]
}

// SendCredentialRequest
// @Summary Send an HTTP request with a credential
// @Tags Credentials
// @Description Send a request to a service with an http credential, which the caller never sees: it is added to the request, and removed from the response.
// @Description Only the bots chosen in the credential can use it, for its hosts and methods. Each use is recorded with the record it is for.
// @Description Redirects are not followed. A failure after the request is sent is told in error with status 200, as the service may have carried it out.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param credentialUID path string true "Credential UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.SendCredentialRequest true "Request"
// @Success 200 {object} workflow.ProxyResponse
// @Header 200 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "The credential is not for requests, or the request is out of its limits"
// @Failure 403 {string} string "The caller is not a bot which can use the credential"
// @Failure 404 {string} string "Project, credential, table or record not found"
// @Failure 409 {string} string "A request with the same Idempotency-Key is in progress"
// @Failure 422 {string} string "The Idempotency-Key was used for another request"
// @Failure 429 {string} string "Too many requests"
// @Failure 500 {string} string "Internal server error"
// @ID sendCredentialRequest
// @Router /projects/{projectUID}/credentials/{credentialUID}/requests [post]
func (credentialRoute) SendRequest(ctx context.Context, user *db.User, project *db.Project, c *db.Credential, f form.SendCredentialRequest) error {
	rctx := ctx.Request().Context()
	// The same limit as the tools of the MCP server, so that the proxy can not be used to flood a service.
	if limit := conf.MCP.CallsPerMinute; limit > 0 {
		if count, reset, err := redis.MCPCalls.Count(rctx, user.ID); err != nil {
			logrus.WithContext(rctx).WithError(err).Warn("Failed to count credential requests")
		} else if count > int64(limit) {
			return ctx.ApiError(http.StatusTooManyRequests, "mcp::rate_limited", limit, int(reset/time.Second))
		}
	}
	task := credentialTask{}
	var err error
	if task.table, err = db.SLTables.GetByUID(rctx, f.TableUID); err == nil && task.table.ProjectID == project.ID {
		task.record, err = db.SLRecords.GetByUID(rctx, f.RecordUID)
	}
	if err != nil && !errors.Is(err, db.ErrSLTableNotFound) && !errors.Is(err, db.ErrSLRecordNotFound) {
		logrus.WithContext(rctx).WithError(err).Error("Failed to get the record of a credential request")
		return ctx.ApiServerError()
	}
	if task.record == nil || task.record.SLTableID != task.table.ID {
		return ctx.ApiError(http.StatusNotFound, "record::not_found")
	}

	send, err := prepareCredentialRequest(rctx, user, project, task, c, workflow.ProxyRequest{Method: f.Method, URL: f.URL, Headers: f.Headers, Body: f.Body})
	if err != nil {
		if isLocalized(err) {
			return ctx.ApiErrorFrom(lo.Ternary(errors.Is(err, errCredentialNotAllowed), http.StatusForbidden, http.StatusBadRequest), err)
		}
		logrus.WithContext(rctx).WithError(err).Error("Failed to prepare credential request")
		return ctx.ApiServerError()
	}
	response, err := send(rctx)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to send credential request")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(response)
}

// ListCredentialUses
// @Summary List the uses of a credential
// @Tags Credentials
// @Description The requests sent with an http credential in the last 180 days, the newest first.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param credentialUID path string true "Credential UID"
// @Param cursor query int false "nextCursor of the previous page"
// @Success 200 {object} dto.ListCredentialUsesResp
// @Failure 400 {string} string "Invalid cursor"
// @Failure 403 {string} string "Not a manager"
// @Failure 404 {string} string "Project or credential not found"
// @Failure 500 {string} string "Internal server error"
// @ID listCredentialUses
// @Router /projects/{projectUID}/credentials/{credentialUID}/uses [get]
func (credentialRoute) ListUses(ctx context.Context, tx dbutil.Transactor, c *db.Credential) error {
	var cursor int64
	if raw := ctx.Query("cursor"); raw != "" {
		var err error
		if cursor, err = strconv.ParseInt(raw, 10, 64); err != nil || cursor < 0 {
			return ctx.ApiError(http.StatusBadRequest, "record::invalid_cursor")
		}
	}
	rctx := ctx.Request().Context()
	uses, err := db.CredentialUses.List(rctx, c.ID, cursor, credentialUsePageSize+1)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to list credential uses")
		return ctx.ApiServerError()
	}
	resp := dto.ListCredentialUsesResp{Items: []*dto.CredentialUse{}}
	if len(uses) > credentialUsePageSize {
		uses = uses[:credentialUsePageSize]
		resp.NextCursor = uses[len(uses)-1].ID
	}
	titles, err := titlesOfUses(rctx, gormOf(tx), uses)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to read the records of credential uses")
		return ctx.ApiServerError()
	}
	for _, use := range uses {
		resp.Items = append(resp.Items, dto.ToCredentialUse(use, titles[signedRecord(use.TableUID, use.RecordUID)]))
	}
	return ctx.ApiSuccess(resp)
}

// titlesOfUses returns the titles of the records keyed by signedRecord, the deleted ones are left out.
func titlesOfUses(ctx stdcontext.Context, tx *gorm.DB, uses []*db.CredentialUse) (map[string]string, error) {
	titles := map[string]string{}
	for tableUID, group := range lo.GroupBy(uses, func(use *db.CredentialUse) string { return use.TableUID }) {
		source, err := newReferenceSource(ctx, tx, tableUID)
		if err != nil {
			return nil, err
		}
		if source == nil {
			continue
		}
		records, err := db.NewSLRecordsStore(tx).ListByUIDs(ctx, source.table.ID, lo.Uniq(lo.Map(group, func(use *db.CredentialUse, _ int) string { return use.RecordUID })))
		if err != nil {
			return nil, errors.Wrap(err, "list records")
		}
		for _, record := range records {
			titles[signedRecord(tableUID, record.UID)] = source.directory.RecordTitle(source.fields, record)
		}
	}
	return titles, nil
}
