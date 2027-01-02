package api

import (
	stdcontext "context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/routeutil"
	"github.com/wuhan005/sayrud/internal/sso"
)

const (
	// referencePurpose is what the links are signed for.
	referencePurpose = "record-reference"
	// maxReferences is the most links of a request.
	maxReferences = 100
)

// GetRecordReference
// @Summary Get a link referring to a record
// @Tags Records
// @Description The link opens the record for the members of the project. Everyone else signed in to the site can only look up its title and stage with
// @Description the link, so it can be used in the tables of other projects. The path is relative to the site.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Success 200 {object} dto.RecordLink
// @Failure 400 {string} string "No secret key configured"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 500 {string} string "Internal server error"
// @ID getRecordReference
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID}/reference [get]
func (schemalessRoute) GetRecordReference(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord) error {
	signature, err := sso.Sign(referencePurpose, signedRecord(table.UID, record.UID))
	if err != nil {
		return ctx.ApiError(http.StatusBadRequest, "credential::secret_key_required")
	}
	return ctx.ApiSuccess(dto.RecordLink{Path: "/base/" + project.UID + "/" + table.UID + "?" + url.Values{"record": {record.UID}, "ref": {signature}}.Encode()})
}

// ResolveReferences
// @Summary Look up the records which links refer to
// @Tags Records
// @Description Returns the current titles and stages of the records, nothing else, also from the projects which the caller has no access to.
// @Description The links which do not refer to a record of the site, or whose record is deleted, are left out.
// @Accept json
// @Produce json
// @Param data body form.ResolveReferences true "Links"
// @Success 200 {array} dto.RecordReference
// @Failure 400 {string} string "Too many links"
// @Failure 500 {string} string "Internal server error"
// @ID resolveReferences
// @Router /references [post]
func (schemalessRoute) ResolveReferences(ctx context.Context, tx dbutil.Transactor, f form.ResolveReferences) error {
	if len(f.Links) > maxReferences {
		return ctx.ApiError(http.StatusBadRequest, "record::too_many_references", maxReferences)
	}
	references, err := resolveReferences(ctx.Request().Context(), gormOf(tx), f.Links)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to resolve references")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(references)
}

// signedRecord is what the link of a record is signed for. The UIDs of the records are chosen by the clients and only unique in the table, so another table
// can have a record with the same one.
func signedRecord(tableUID, recordUID string) string {
	return tableUID + "/" + recordUID
}

var referencePath = regexp.MustCompile(`^/base/[^/]+/([^/]+)`)

// referencedRecord returns the UIDs of the table and the record which the link refers to, or false if the link is not signed by this site.
func referencedRecord(link string) (string, string, bool) {
	parsed, err := url.Parse(link)
	if err != nil {
		return "", "", false
	}
	path := referencePath.FindStringSubmatch(parsed.Path)
	if path == nil {
		return "", "", false
	}
	uid := parsed.Query().Get("record")
	return path[1], uid, sso.Verify(referencePurpose, signedRecord(path[1], uid), parsed.Query().Get("ref"))
}

// referenceSource is a table with what titles its records.
type referenceSource struct {
	table     *db.SLTable
	fields    db.SLFieldList
	directory *routeutil.Directory
}

// newReferenceSource returns nil if the table or its project is deleted.
func newReferenceSource(ctx stdcontext.Context, tx *gorm.DB, tableUID string) (*referenceSource, error) {
	table, err := db.NewSLTablesStore(tx).GetByUID(ctx, tableUID)
	if err == nil {
		_, err = db.NewProjectsStore(tx).GetByID(ctx, table.ProjectID)
	}
	if errors.Is(err, db.ErrSLTableNotFound) || errors.Is(err, db.ErrProjectNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, errors.Wrap(err, "get table")
	}
	source := &referenceSource{table: table}
	if source.fields, err = db.NewSLFieldsStore(tx).ListByTableID(ctx, table.ID); err != nil {
		return nil, errors.Wrap(err, "list fields")
	}
	if source.directory, err = routeutil.LoadDirectory(ctx, tx, table.ProjectID); err != nil {
		return nil, errors.Wrap(err, "load members")
	}
	return source, nil
}

// reference returns the title and the stage of the record.
func (s *referenceSource) reference(link string, record *db.SLRecord) *dto.RecordReference {
	reference := &dto.RecordReference{Link: link, Title: s.directory.RecordTitle(s.fields, record)}
	if stage := s.fields.ByRole(db.FieldRoleStage); stage != nil {
		data, options := map[string]interface{}{}, []dto.ReferenceStage{}
		_ = json.Unmarshal(record.Data, &data)
		metadata, _ := stage.Metadata.Data().(map[string]interface{})
		raw, _ := json.Marshal(metadata["options"])
		_ = json.Unmarshal(raw, &options)
		if option, ok := lo.Find(options, func(o dto.ReferenceStage) bool { return o.UID == data[stage.UID] }); ok {
			reference.Stage = &option
		}
	}
	return reference
}

func resolveReferences(ctx stdcontext.Context, tx *gorm.DB, links []string) ([]*dto.RecordReference, error) {
	type target struct{ link, tableUID, recordUID string }
	targets := lo.FilterMap(lo.Uniq(links), func(link string, _ int) (target, bool) {
		tableUID, recordUID, ok := referencedRecord(link)
		return target{link, tableUID, recordUID}, ok
	})
	references := []*dto.RecordReference{}
	for _, group := range lo.PartitionBy(targets, func(t target) string { return t.tableUID }) {
		source, err := newReferenceSource(ctx, tx, group[0].tableUID)
		if err != nil {
			return nil, err
		}
		if source == nil {
			continue
		}
		list, err := db.NewSLRecordsStore(tx).ListByUIDs(ctx, source.table.ID, lo.Map(group, func(t target, _ int) string { return t.recordUID }))
		if err != nil {
			return nil, errors.Wrap(err, "list records")
		}
		records := lo.KeyBy(list, func(r *db.SLRecord) string { return r.UID })
		for _, t := range group {
			if record := records[t.recordUID]; record != nil {
				references = append(references, source.reference(t.link, record))
			}
		}
	}
	return references, nil
}
