package shortcut

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/i18n"
)

func TestInputDataWithoutDirectory(t *testing.T) {
	created := time.Date(2026, 11, 7, 8, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	record := &db.SLRecord{Model: dbutil.Model{CreatedAt: created, UpdatedAt: created.Add(time.Hour)}, Data: datatypes.JSON(`{"text":"hello"}`)}
	for _, fields := range [][]*db.SLField{
		{field("text", db.TextFieldType, nil)},
		{field("text", db.TextFieldType, nil), field("created", db.CreatedAtFieldType, nil), field("updated", db.UpdatedAtFieldType, nil)},
	} {
		// A nil connection fails if timestamp inputs try to query the directory.
		data, err := inputData(context.Background(), nil, 1, fields, record)
		require.NoError(t, err)
		require.Equal(t, "hello", data["text"])
		if len(fields) > 1 {
			require.Equal(t, "2026-11-07T00:30:00Z", data["created"])
			require.Equal(t, "2026-11-07T01:30:00Z", data["updated"])
		}
	}
}

type testNetworkSettingsStore struct {
	db.SettingsStore
	settings db.SystemSettings
	err      error
}

func (s *testNetworkSettingsStore) GetSystem(context.Context) (*db.SystemSettings, error) {
	return &s.settings, s.err
}

func TestRunCustomNetworkAllowlist(t *testing.T) {
	previous := db.Settings
	t.Cleanup(func() { db.Settings = previous })
	store := &testNetworkSettingsStore{settings: db.DefaultSystemSettings()}
	db.Settings = store

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	custom := &db.CustomFieldShortcut{
		Code:           `function execute(p, context) { return context.fetch(p.url).status }`,
		Domains:        datatypes.NewJSONType([]string{u.Hostname()}),
		TimeoutSeconds: 5,
	}
	params := map[string]interface{}{"url": server.URL}
	_, err = RunCustom(context.Background(), custom, nil, params, Env{})
	require.ErrorContains(t, err, "is not public")

	store.settings.NetworkAllowlist = []string{u.Hostname()}
	result, err := RunCustom(context.Background(), custom, nil, params, Env{})
	require.NoError(t, err)
	require.Equal(t, float64(http.StatusNoContent), result.Value)

	store.settings.NetworkAllowlist = nil
	_, err = RunCustom(context.Background(), custom, nil, params, Env{})
	require.ErrorContains(t, err, "is not public", "clearing the allowlist applies to the next run")

	store.err = errors.New("settings unavailable")
	_, err = RunCustom(context.Background(), custom, nil, params, Env{})
	var shortcutErr *Error
	require.ErrorAs(t, err, &shortcutErr)
	require.Equal(t, "shortcut::internal_error", shortcutErr.Key)
	require.True(t, shortcutErr.Transient)
}

func field(uid string, t db.SLFieldType, metadata map[string]interface{}) *db.SLField {
	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	return &db.SLField{UID: uid, Label: uid, Type: t, Metadata: datatypes.NewJSONType[db.SLFieldMetadata](metadata)}
}

func selectField(uid string, t db.SLFieldType, names ...string) *db.SLField {
	options := make([]interface{}, 0, len(names))
	for i, name := range names {
		options = append(options, map[string]interface{}{"uid": "opt" + string(rune('A'+i)), "name": name, "color": i})
	}
	return field(uid, t, map[string]interface{}{"options": options})
}

func TestInputValue(t *testing.T) {
	s := selectField("fldSSSSSSS", db.SingleSelectFieldType, "Bug", "Feature")
	m := selectField("fldMMMMMMM", db.MultiSelectFieldType, "UI", "API")
	require.Equal(t, "hello", InputValue(field("fldTTTTTTT", db.TextFieldType, nil), "hello"))
	require.Nil(t, InputValue(field("fldTTTTTTT", db.TextFieldType, nil), ""))
	require.Equal(t, 1.5, InputValue(field("fldNNNNNNN", db.NumberFieldType, nil), 1.5))
	require.Equal(t, false, InputValue(field("fldCCCCCCC", db.CheckboxFieldType, nil), nil))
	require.Equal(t, "Feature", InputValue(s, "optB"))
	require.Nil(t, InputValue(s, "optZ"))
	require.Equal(t, []string{"UI", "API"}, InputValue(m, []interface{}{"optA", "optB"}))
	require.Nil(t, InputValue(m, []interface{}{}))
	require.Equal(t, "# Title", InputValue(field("fldLLLLLLL", db.LongTextFieldType, nil), "# Title"))
	link := field("fldUUUUUUU", db.URLFieldType, nil)
	require.Equal(t, "https://example.com", InputValue(link, map[string]interface{}{"url": "https://example.com", "title": "Docs"}))
	require.Nil(t, InputValue(link, nil))
}

func TestCellValue(t *testing.T) {
	s := selectField("fldSSSSSSS", db.SingleSelectFieldType, "Bug", "Feature")
	m := selectField("fldMMMMMMM", db.MultiSelectFieldType, "UI", "API")

	for _, tc := range []struct {
		field  *db.SLField
		result interface{}
		want   interface{}
	}{
		{field("fldTTTTTTT", db.TextFieldType, nil), "  hi  ", "hi"},
		{field("fldTTTTTTT", db.TextFieldType, nil), float64(3), "3"},
		{field("fldTTTTTTT", db.TextFieldType, nil), map[string]interface{}{"a": float64(1)}, `{"a":1}`},
		{field("fldTTTTTTT", db.TextFieldType, nil), "", nil},
		{field("fldLLLLLLL", db.LongTextFieldType, nil), "# Title\n\ntext\n", "# Title\n\ntext"},
		{field("fldUUUUUUU", db.URLFieldType, nil), "https://example.com", map[string]interface{}{"url": "https://example.com"}},
		{field("fldUUUUUUU", db.URLFieldType, nil), map[string]interface{}{"url": "https://example.com", "title": "Docs"}, map[string]interface{}{"url": "https://example.com", "title": "Docs"}},
		{field("fldUUUUUUU", db.URLFieldType, nil), " ", nil},
		{field("fldNNNNNNN", db.NumberFieldType, nil), "1,234.5 元", 1234.5},
		{field("fldNNNNNNN", db.NumberFieldType, nil), float64(7), float64(7)},
		{field("fldCCCCCCC", db.CheckboxFieldType, nil), "TRUE", true},
		{field("fldDDDDDDD", db.DateTimeFieldType, nil), "2026-10-02", "2026-10-02T00:00:00Z"},
		{field("fldDDDDDDD", db.DateTimeFieldType, nil), float64(0), "1970-01-01T00:00:00Z"},
		{s, "bug", "optA"},
		{s, "optB", "optB"},
		{m, []interface{}{"API", "ui", "API"}, []interface{}{"optB", "optA"}},
		{m, "UI", []interface{}{"optA"}},
		{m, []interface{}{}, nil},
	} {
		got, err := CellValue(tc.field, tc.result)
		require.NoError(t, err, "%v", tc.result)
		require.Equal(t, tc.want, got, "%v", tc.result)
	}

	for _, tc := range []struct {
		field  *db.SLField
		result interface{}
	}{
		{field("fldNNNNNNN", db.NumberFieldType, nil), "1 or 2"},
		{field("fldNNNNNNN", db.NumberFieldType, nil), true},
		{s, "Question"},
		{s, float64(1)},
		{m, []interface{}{"UI", "Other"}},
		{field("fldDDDDDDD", db.DateTimeFieldType, nil), "tomorrow"},
		{field("fldUUUUUUU", db.URLFieldType, nil), "example"},
		{field("fldUUUUUUU", db.URLFieldType, nil), float64(1)},
	} {
		_, err := CellValue(tc.field, tc.result)
		var shortcutErr *Error
		require.ErrorAs(t, err, &shortcutErr, "%v", tc.result)
		require.Equal(t, "shortcut::invalid_output", shortcutErr.Key)
	}
}

func TestRemovedBuiltins(t *testing.T) {
	for _, id := range []string{"ai_classify", "ai_tag", "ai_translate", "ai_summarize", "ai_extract", "ai_custom"} {
		def, err := Lookup(context.Background(), id)
		require.Nil(t, def, id)
		var shortcutErr *Error
		require.ErrorAs(t, err, &shortcutErr, id)
		require.Equal(t, "shortcut::not_found", shortcutErr.Key, id)
	}
}

func TestValidate(t *testing.T) {
	text := field("fldTTTTTTT", db.TextFieldType, nil)
	formula := field("fldFFFFFFF", db.FormulaFieldType, nil)
	target := selectField("fldSSSSSSS", db.SingleSelectFieldType, "A")
	fields := []*db.SLField{text, formula, target}
	classify := &db.CustomFieldShortcut{
		UID:        "fscAAAAAAA",
		ResultType: db.SingleSelectFieldType,
		Code:       `function execute() { return "A" }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{
			{Key: "source", Label: i18n.LocalText{"": "Source"}, Widget: db.ShortcutWidgetFieldSelect, Required: true},
			{Key: "language", Label: i18n.LocalText{"": "Language"}, Widget: db.ShortcutWidgetSelect, Options: []db.ShortcutOption{{Value: "English", Label: i18n.LocalText{"": "English"}}}},
			{Key: "prompt", Label: i18n.LocalText{"": "Prompt"}, Widget: db.ShortcutWidgetPrompt},
		}}}),
		Enabled: true,
	}

	got, err := Validate(classify, fields, target, &db.FieldShortcut{ID: classify.UID, Inputs: map[string]interface{}{"source": " fldTTTTTTT ", "unknown": "x"}, AutoUpdate: true})
	require.NoError(t, err)
	require.Equal(t, &db.FieldShortcut{ID: classify.UID, Inputs: map[string]interface{}{"source": "fldTTTTTTT"}, AutoUpdate: true}, got)

	for name, tc := range map[string]struct {
		def    *db.CustomFieldShortcut
		field  *db.SLField
		inputs map[string]interface{}
		key    string
	}{
		"required":         {classify, target, map[string]interface{}{}, "shortcut::input_required"},
		"self":             {classify, target, map[string]interface{}{"source": "fldSSSSSSS"}, "shortcut::invalid_input_field"},
		"formula":          {classify, target, map[string]interface{}{"source": "fldFFFFFFF"}, "shortcut::invalid_input_field"},
		"missing":          {classify, target, map[string]interface{}{"source": "fldXXXXXXX"}, "shortcut::invalid_input_field"},
		"type":             {classify, text, map[string]interface{}{"source": "fldSSSSSSS"}, "shortcut::unsupported_type"},
		"option":           {classify, target, map[string]interface{}{"source": "fldTTTTTTT", "language": "Klingon"}, "shortcut::invalid_option"},
		"prompt reference": {classify, target, map[string]interface{}{"source": "fldTTTTTTT", "prompt": "Use {fldFFFFFFF}"}, "shortcut::invalid_input_field"},
	} {
		_, err := Validate(tc.def, fields, tc.field, &db.FieldShortcut{ID: tc.def.UID, Inputs: tc.inputs})
		var shortcutErr *Error
		require.ErrorAs(t, err, &shortcutErr, name)
		require.Equal(t, tc.key, shortcutErr.Key, name)
	}
}

func TestValidateCycle(t *testing.T) {
	a := field("fldAAAAAAA", db.TextFieldType, nil)
	b := field("fldBBBBBBB", db.TextFieldType, nil)
	c := field("fldCCCCCCC", db.TextFieldType, nil)
	b.Shortcut = &db.FieldShortcut{ID: "fscAAAAAAA", Inputs: map[string]interface{}{"source": "fldAAAAAAA"}}
	c.Shortcut = &db.FieldShortcut{ID: "fscBBBBBBB", Inputs: map[string]interface{}{"prompt": "Rewrite {fldBBBBBBB}"}}
	fields := []*db.SLField{a, b, c}
	summarize := &db.CustomFieldShortcut{
		UID:        "fscAAAAAAA",
		ResultType: db.TextFieldType,
		Code:       `function execute(params) { return params.source }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{
			{Key: "source", Label: i18n.LocalText{"": "Source"}, Widget: db.ShortcutWidgetFieldSelect, Required: true},
		}}}),
		Enabled: true,
	}

	// a <- b <- c, so a can not read c.
	_, err := Validate(summarize, fields, a, &db.FieldShortcut{ID: summarize.UID, Inputs: map[string]interface{}{"source": "fldCCCCCCC"}})
	var shortcutErr *Error
	require.ErrorAs(t, err, &shortcutErr)
	require.Equal(t, "shortcut::cycle", shortcutErr.Key)

	_, err = Validate(summarize, fields, c, &db.FieldShortcut{ID: summarize.UID, Inputs: map[string]interface{}{"source": "fldAAAAAAA"}})
	require.NoError(t, err)

	require.ElementsMatch(t, []string{"fldBBBBBBB"}, Dependencies(c.Shortcut))
}

func TestExecuteFieldOptions(t *testing.T) {
	target := selectField("fldSSSSSSS", db.SingleSelectFieldType, "A", "B: detail")
	def := &db.CustomFieldShortcut{
		UID: "fscAAAAAAA", ResultType: db.SingleSelectFieldType, Enabled: true, TimeoutSeconds: 5,
		Code:     `function execute(params) { return params.categories[params.categories.length - 1] }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{{Key: "categories", Label: i18n.LocalText{"": "Categories"}, Widget: db.ShortcutWidgetFieldOptions, Required: true}}}}),
	}
	target.Shortcut = &db.FieldShortcut{ID: def.UID, Inputs: map[string]interface{}{"categories": "stale text"}, AutoUpdate: true}
	normalized, err := Validate(def, nil, target, target.Shortcut)
	require.NoError(t, err)
	require.Empty(t, normalized.Inputs)
	target.Shortcut = normalized
	value, err := Execute(context.Background(), def, nil, target, nil, Env{})
	require.NoError(t, err)
	require.Equal(t, "optB", value)

	// Adding a category immediately supplies it to the script, without changing shortcut inputs.
	target.Metadata = selectField(target.UID, target.Type, "A", "B: detail", "C").Metadata
	value, err = Execute(context.Background(), def, nil, target, nil, Env{})
	require.NoError(t, err)
	require.Equal(t, "optC", value)

	for _, names := range [][]string{nil, {"A", "A"}, {" "}} {
		target.Metadata = selectField(target.UID, target.Type, names...).Metadata
		_, err = Validate(def, nil, target, target.Shortcut)
		require.Error(t, err)
	}
}

func TestExecutePrompt(t *testing.T) {
	name := field("fldNNNNNNN", db.TextFieldType, nil)
	count := field("fldCCCCCCC", db.NumberFieldType, nil)
	target := field("fldTTTTTTT", db.TextFieldType, nil)
	target.Shortcut = &db.FieldShortcut{ID: "fscAAAAAAA", Inputs: map[string]interface{}{"prompt": "Double {fldCCCCCCC} for {fldNNNNNNN}"}}
	def := &db.CustomFieldShortcut{
		UID:        "fscAAAAAAA",
		ResultType: db.TextFieldType,
		Code:       `function execute(params) { return params.prompt }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{
			{Key: "prompt", Label: i18n.LocalText{"": "Prompt"}, Widget: db.ShortcutWidgetPrompt, Required: true},
		}}}),
		Enabled: true,
	}

	value, err := Execute(context.Background(), def, []*db.SLField{name, count, target}, target,
		map[string]interface{}{"fldCCCCCCC": float64(21), "fldNNNNNNN": "Alice"}, Env{})
	require.NoError(t, err)
	require.Equal(t, "Double 21 for Alice", value)
}

func TestExecuteScript(t *testing.T) {
	sso := conf.Auth.SecretKey
	t.Cleanup(func() { conf.Auth.SecretKey = sso })
	conf.Auth.SecretKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

	secrets, err := EncodeSecrets(map[string]string{"token": "abc"})
	require.NoError(t, err)
	decoded, err := DecodeSecrets(secrets)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"token": "abc"}, decoded)

	source := field("fldTTTTTTT", db.TextFieldType, nil)
	target := field("fldNNNNNNN", db.NumberFieldType, nil)
	target.Shortcut = &db.FieldShortcut{ID: "fscAAAAAAA", Inputs: map[string]interface{}{"text": "fldTTTTTTT", "unit": "chars"}}
	custom := &db.CustomFieldShortcut{
		UID:        "fscAAAAAAA",
		ResultType: db.NumberFieldType,
		Code:       `async function execute(params, context) { return params.unit === "chars" ? String(params.text.length) : -1 }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{
			{Key: "text", Label: i18n.LocalText{"": "Text"}, Widget: db.ShortcutWidgetFieldSelect, Required: true},
			{Key: "unit", Label: i18n.LocalText{"": "Unit"}, Widget: db.ShortcutWidgetSelect, Options: []db.ShortcutOption{{Value: "chars", Label: i18n.LocalText{"": "Chars"}}}},
		}}}),
		Domains:        datatypes.NewJSONType([]string{}),
		Credentials:    datatypes.NewJSONType([]db.ShortcutCredential{}),
		Secrets:        secrets,
		TimeoutSeconds: 5,
		Enabled:        true,
	}
	value, err := Execute(context.Background(), custom, []*db.SLField{source, target}, target, map[string]interface{}{"fldTTTTTTT": "hello"}, Env{})
	require.NoError(t, err)
	require.Equal(t, float64(5), value)

	custom.Code = `function execute() { throw new Error("quota exceeded") }`
	// Empty inputs clear the cell without executing the script.
	value, err = Execute(context.Background(), custom, []*db.SLField{source, target}, target, map[string]interface{}{}, Env{})
	require.NoError(t, err)
	require.Nil(t, value)

	_, err = Execute(context.Background(), custom, []*db.SLField{source, target}, target, map[string]interface{}{"fldTTTTTTT": "hello"}, Env{})
	var shortcutErr *Error
	require.ErrorAs(t, err, &shortcutErr)
	require.Equal(t, "shortcut::script_error", shortcutErr.Key)
	require.Equal(t, "Error: quota exceeded", shortcutErr.Detail)
}

func TestErrorText(t *testing.T) {
	tr := func(key string, args ...interface{}) string {
		switch key {
		case "shortcut::input_required":
			return "required: " + args[0].(string)
		case "custom::source":
			return "Source"
		}
		return key
	}
	require.Equal(t, "required: Source", ErrorText(tr, "en", db.ShortcutJobError{Key: "shortcut::input_required", Args: []i18n.LocalText{{"": "custom::source"}}}))
	require.Equal(t, "shortcut::script_error: boom", ErrorText(tr, "en", db.ShortcutJobError{Key: "shortcut::script_error", Detail: "boom"}))
	require.Empty(t, ErrorText(tr, "en", db.ShortcutJobError{}))
}

func TestLocalizedScriptErrorSurvivesJobStorage(t *testing.T) {
	for _, language := range []string{"javascript", "typescript"} {
		_, err := RunCustom(context.Background(), &db.CustomFieldShortcut{
			Language: language,
			Code: `export async function execute() {
  throw Object.assign(new Error("Request failed"), {
    i18n: {key: "request_failed", messages: {en: "Request failed (HTTP {status}).", "zh-CN": "请求失败（HTTP {status}）。"}, params: {status: 429}}
  });
}`,
		}, nil, nil, Env{})
		var shortcutErr *Error
		require.ErrorAs(t, err, &shortcutErr)
		require.NotNil(t, shortcutErr.I18n)
		raw, err := json.Marshal(shortcutErr.JobError())
		require.NoError(t, err)
		var stored db.ShortcutJobError
		require.NoError(t, json.Unmarshal(raw, &stored))
		require.Equal(t, "request_failed", stored.I18n.Key)
		tr := func(string, ...interface{}) string { return "Script failed" }
		require.Equal(t, "Script failed: Request failed (HTTP 429).", ErrorText(tr, "en", stored))
		require.Equal(t, "Script failed: 请求失败（HTTP 429）。", ErrorText(tr, "zh-CN", stored))
		require.Equal(t, "Script failed: Request failed (HTTP 429).", ErrorText(tr, "de", stored))
	}
}

func TestLocalizedFormValidationError(t *testing.T) {
	custom := &db.CustomFieldShortcut{UID: "fscAAAAAAA", ResultType: db.TextFieldType,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{{Key: "text", Label: i18n.LocalText{"en": "Source", "zh-CN": "来源"}, Widget: db.ShortcutWidgetText, Required: true}}}})}
	_, err := Validate(custom, nil, field("fldAAAAAAA", db.TextFieldType, nil), &db.FieldShortcut{ID: custom.UID})
	var validation *Error
	require.ErrorAs(t, err, &validation)
	raw, err := json.Marshal(validation.JobError())
	require.NoError(t, err)
	var stored db.ShortcutJobError
	require.NoError(t, json.Unmarshal(raw, &stored))
	tr := func(_ string, args ...interface{}) string { return args[0].(string) + " required" }
	require.Equal(t, "Source required", ErrorText(tr, "en", stored))
	require.Equal(t, "来源 required", ErrorText(tr, "zh-CN", stored))
}
