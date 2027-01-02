package route

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/sso"
)

func TestRecordReferences(t *testing.T) {
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	ctx := context.Background()
	f := newMCPFixture(t)
	stage, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Stage", Type: db.SingleSelectFieldType, Role: db.FieldRoleStage, Position: 9, Metadata: map[string]interface{}{
		"options": []args{{"uid": "optWorking", "name": "Working", "color": 8}, {"uid": "optEnded", "name": "Done", "color": 1}},
	}})
	require.NoError(t, err)
	record := f.connect(f.botAll).createRecord(args{f.field.UID: "Rotate the keys\nwith a **secret** note", stage.UID: "optWorking"})
	path := f.base + "/tables/" + f.table.UID + "/records/" + record.UID

	linkOf := func(auth, path string) string {
		t.Helper()
		response := call(t, f.router, auth, http.MethodGet, path+"/reference", "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var link struct{ Data dto.RecordLink }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &link))
		return link.Data.Path
	}
	link := linkOf(f.token, path)
	assert.True(t, strings.HasPrefix(link, "/base/"+f.project.UID+"/"+f.table.UID+"?record="+record.UID+"&ref="), link)
	outsider := f.tokenOf(f.member("outsider", ""), []db.AccessTokenScope{db.AccessTokenScopeRead})
	assert.Equal(t, http.StatusForbidden, call(t, f.router, outsider, http.MethodGet, path+"/reference", "").Code)

	resolve := func(links ...string) []*dto.RecordReference {
		t.Helper()
		raw, _ := json.Marshal(args{"links": links})
		response := call(t, f.router, outsider, http.MethodPost, "/_/references", string(raw))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var out struct{ Data []*dto.RecordReference }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &out))
		return out.Data
	}
	absolute := "https://sayrud.example.com" + link
	assert.Equal(t, []*dto.RecordReference{{Link: absolute, Title: "Rotate the keys", Stage: &dto.ReferenceStage{UID: "optWorking", Name: "Working", Color: 8}}}, resolve(absolute, absolute), "only the title and the stage")
	assert.Equal(t, http.StatusUnauthorized, call(t, f.router, "", http.MethodPost, "/_/references", `{"links":["`+link+`"]}`).Code)
	tooMany, _ := json.Marshal(args{"links": lo.Times(101, func(int) string { return link })})
	assert.Equal(t, http.StatusBadRequest, call(t, f.router, outsider, http.MethodPost, "/_/references", string(tooMany)).Code)
	c := f.connect(outsider)
	var reference dto.RecordReference
	c.call("get_reference", args{"link": link}, &reference)
	assert.Equal(t, "Rotate the keys", reference.Title)

	// A record of another table with the same UID, which the clients choose, does not lead to this one.
	mine, err := db.SLTables.Create(ctx, f.projects[1].ID, db.CreateSLTableOptions{Name: "Mine"})
	require.NoError(t, err)
	twin, err := db.SLRecords.Create(ctx, mine.ID, json.RawMessage(`{}`), db.SLRecordWriter{})
	require.NoError(t, err)
	require.NoError(t, f.db.Model(twin).Update("uid", record.UID).Error)
	signed, err := sso.Sign("record-reference", mine.UID+"/"+record.UID)
	require.NoError(t, err)
	forged := "/base/" + f.projects[1].UID + "/" + mine.UID + "?record=" + record.UID + "&ref=" + signed
	signature := func(link string) string { return link[strings.Index(link, "&ref=")+5:] }
	assert.NotEqual(t, signature(link), signature(forged))
	assert.Equal(t, record.UID, resolve(forged)[0].Title, "an untitled record is called by its UID")
	assert.Nil(t, resolve(forged)[0].Stage)
	for name, bad := range map[string]string{
		"signature of another table": strings.Replace(link, signature(link), signature(forged), 1),
		"no signature":               link[:strings.Index(link, "&ref=")],
		"another record":             strings.Replace(link, record.UID, "recother0000", 1),
		"another page":               strings.Replace(link, "/base/", "/bases/", 1),
		"not a link":                 "%zz",
	} {
		assert.Empty(t, resolve(bad), name)
	}
	assert.Equal(t, "The link does not refer to a record, or the record is deleted", c.fail("get_reference", args{"link": "https://example.com"}))

	// The current values are told, until the record or its project is deleted.
	require.Equal(t, http.StatusNoContent, call(t, f.router, f.botAll, http.MethodPut, path, `{"data":{"`+f.field.UID+`":"Rotated","`+stage.UID+`":"optEnded"}}`).Code)
	assert.Equal(t, "Done", resolve(link, forged)[0].Stage.Name)
	second := linkOf(f.token, f.base+"/tables/"+f.table.UID+"/records/"+f.createRecord(f.token, "Second"))
	assert.ElementsMatch(t, []string{link + " Rotated", absolute + " Rotated", second + " Second", forged + " " + record.UID},
		lo.Map(resolve(link, forged, second, "%zz", absolute), func(r *dto.RecordReference, _ int) string { return r.Link + " " + r.Title }))
	require.NoError(t, db.Projects.DeleteByID(ctx, f.projects[1].ID))
	assert.Len(t, resolve(link, forged), 1)
	require.Equal(t, http.StatusNoContent, call(t, f.router, f.token, http.MethodDelete, path, "").Code)
	assert.Empty(t, resolve(link))

	sso.SetKey(nil)
	other := f.createRecord(f.token, "other")
	response := call(t, f.router, f.token, http.MethodGet, f.base+"/tables/"+f.table.UID+"/records/"+other+"/reference", "")
	assert.Equal(t, http.StatusBadRequest, response.Code, "the site has no key to sign with")
	assert.Empty(t, resolve(link))
}
