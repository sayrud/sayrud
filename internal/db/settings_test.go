package db

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/i18n"
)

func TestParseSystemSettings(t *testing.T) {
	defaults := SystemSettings{SiteName: "Sayrud", AllowSignUp: true, PasswordMinLength: 8, SessionTTLDays: 30}

	require.Equal(t, defaults, ParseSystemSettings(nil, defaults))
	require.Equal(t, defaults, ParseSystemSettings([]byte("not json"), defaults))

	got := ParseSystemSettings([]byte(`{"siteName":"Acme","allowSignUp":false}`), defaults)
	require.Equal(t, SystemSettings{SiteName: "Acme", AllowSignUp: false, PasswordMinLength: 8, SessionTTLDays: 30}, got)

	// Out-of-range numbers and blank site names fall back to the defaults.
	got = ParseSystemSettings([]byte(`{"passwordMinLength":3,"sessionTTLDays":9999,"siteName":"  "}`), defaults)
	require.Equal(t, defaults, got)
}

func TestSystemSettingsValidate(t *testing.T) {
	ok := SystemSettings{SiteName: "Sayrud", AllowSignUp: true, PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 5}
	require.NoError(t, ok.Validate())

	for _, s := range []SystemSettings{
		{SiteName: "", PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 5},
		{SiteName: "   ", PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 5},
		{SiteName: "这是一个非常非常非常非常非常非常非常非常非常非常长的站点名称超过三十二", PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 5},
		{SiteName: "a", PasswordMinLength: 7, SessionTTLDays: 30, MemberBotLimit: 5},
		{SiteName: "a", PasswordMinLength: 65, SessionTTLDays: 30, MemberBotLimit: 5},
		{SiteName: "a", PasswordMinLength: 8, SessionTTLDays: 0, MemberBotLimit: 5},
		{SiteName: "a", PasswordMinLength: 8, SessionTTLDays: 366, MemberBotLimit: 5},
		{SiteName: "a", PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 0},
		{SiteName: "a", PasswordMinLength: 8, SessionTTLDays: 30, MemberBotLimit: 51},
	} {
		require.Error(t, s.Validate(), "%+v", s)
	}
}

func TestSystemSettingsNetworkAllowlist(t *testing.T) {
	defaults := DefaultSystemSettings()
	require.Empty(t, defaults.NetworkAllowlist)
	require.NotNil(t, defaults.NetworkAllowlist)

	for _, tc := range []struct {
		entry, prefix string
	}{
		{" 10.0.0.10 ", "10.0.0.10/32"},
		{"192.168.1.100/24", "192.168.1.0/24"},
		{"::1", "::1/128"},
		{"fd00::1234/64", "fd00::/64"},
		{"::ffff:10.0.0.10", "10.0.0.10/32"},
		{"::ffff:192.168.1.100/120", "192.168.1.0/24"},
		{"0.0.0.0/0", "0.0.0.0/0"},
		{"::/0", "::/0"},
	} {
		settings := defaults
		settings.NetworkAllowlist = []string{tc.entry}
		require.NoError(t, settings.Validate())
		prefixes, err := ParseNetworkAllowlist(settings.NetworkAllowlist)
		require.NoError(t, err)
		require.Equal(t, []netip.Prefix{netip.MustParsePrefix(tc.prefix)}, prefixes)
	}

	for _, entry := range []string{"", " ", "localhost", "https://10.0.0.1", "10.0.0.1:80", "10.0.0.0/33", "::/129", "fe80::1%en0", "fe80::1%en0/64"} {
		settings := defaults
		settings.NetworkAllowlist = []string{"10.0.0.10", entry}
		var e *i18n.Error
		require.ErrorAs(t, settings.Validate(), &e, entry)
		require.Equal(t, "settings::invalid_network_allowlist", e.Key)
		prefixes, err := ParseNetworkAllowlist(settings.NetworkAllowlist)
		require.Error(t, err)
		require.Nil(t, prefixes, "invalid entries must not partially allow a network")
	}

	raw := []byte(`{"networkAllowlist":["10.0.0.10","fd00::/64"]}`)
	require.Equal(t, []string{"10.0.0.10", "fd00::/64"}, ParseSystemSettings(raw, defaults).NetworkAllowlist)
	for _, raw := range []string{`{}`, `{"networkAllowlist":null}`, `{"networkAllowlist":["10.0.0.10","bad"]}`} {
		require.Equal(t, defaults.NetworkAllowlist, ParseSystemSettings([]byte(raw), defaults).NetworkAllowlist)
	}
}

func TestSystemSettingsNetworkAllowlistStore(t *testing.T) {
	store := NewSettingsStore(newTestDB(t, &Setting{}))
	want := DefaultSystemSettings()
	want.NetworkAllowlist = []string{"10.0.0.10", "192.168.1.0/24", "fd00::/64"}
	require.NoError(t, store.SaveSystem(context.Background(), want))
	got, err := store.GetSystem(context.Background())
	require.NoError(t, err)
	require.Equal(t, want, *got)

	want.NetworkAllowlist = []string{}
	require.NoError(t, store.SaveSystem(context.Background(), want))
	got, err = store.GetSystem(context.Background())
	require.NoError(t, err)
	require.Empty(t, got.NetworkAllowlist)
}

func TestNormalizeExternalURL(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"  ", "", true},
		{"https://sayrud.example.com", "https://sayrud.example.com", true},
		{"https://sayrud.example.com/", "https://sayrud.example.com", true},
		{"http://127.0.0.1:2830", "http://127.0.0.1:2830", true},
		{"https://example.com/sayrud", "", false},
		{"https://example.com?a=1", "", false},
		{"https://user:pass@example.com", "", false},
		{"ftp://example.com", "", false},
		{"example.com", "", false},
	} {
		got, ok := NormalizeExternalURL(tc.in)
		assert.Equal(t, tc.ok, ok, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
}

func TestSystemSettings_SignIn(t *testing.T) {
	defaults := DefaultSystemSettings()
	assert.True(t, defaults.AllowPasswordSignIn)
	assert.Empty(t, defaults.ExternalURL)

	got := ParseSystemSettings([]byte(`{"externalURL":"https://a.example.com/","allowPasswordSignIn":false}`), defaults)
	assert.Equal(t, "https://a.example.com", got.ExternalURL)
	assert.False(t, got.AllowPasswordSignIn)
	assert.Empty(t, ParseSystemSettings([]byte(`{"externalURL":"https://a.example.com/x"}`), defaults).ExternalURL)

	s := defaults
	s.ExternalURL = "https://a.example.com/x"
	var e *i18n.Error
	require.ErrorAs(t, s.Validate(), &e)
	assert.Equal(t, "settings::invalid_external_url", e.Key)
}

func TestParseUserSettings(t *testing.T) {
	defaults := DefaultUserSettings()
	notifications := NotificationSettings{Muted: []NotificationType{}, NoEmail: []NotificationType{}, EmailFrequency: EmailHourly}
	require.Equal(t, UserSettings{Theme: ThemeLight, Language: i18n.LangZhCN, Notifications: notifications}, defaults)

	require.Equal(t, defaults, ParseUserSettings(nil, defaults))
	require.Equal(t, UserSettings{Theme: ThemeDark, Language: i18n.LangZhCN, Notifications: notifications}, ParseUserSettings([]byte(`{"theme":"dark"}`), defaults))
	require.Equal(t, UserSettings{Theme: ThemeSystem, Language: i18n.LangZhCN, Notifications: notifications}, ParseUserSettings([]byte(`{"theme":"system"}`), defaults))
	require.Equal(t, defaults, ParseUserSettings([]byte(`{"theme":"purple"}`), defaults))
}

func TestNotificationSettings(t *testing.T) {
	defaults := DefaultUserSettings()
	got := ParseUserSettings([]byte(`{"notifications":{"muted":["ended"],"noEmail":["assigned"],"emailFrequency":"daily"}}`), defaults)
	assert.Equal(t, NotificationSettings{Muted: []NotificationType{NotificationEnded}, NoEmail: []NotificationType{NotificationAssigned}, EmailFrequency: EmailDaily}, got.Notifications)
	for _, raw := range []string{`{"emailFrequency":"weekly"}`, `{"muted":["liked"]}`, `{"noEmail":["liked"]}`} {
		s := ParseUserSettings([]byte(`{"notifications":`+raw+`}`), defaults)
		assert.Equal(t, defaults, s, raw)
		require.NoError(t, json.Unmarshal([]byte(raw), &s.Notifications))
		var e *i18n.Error
		require.ErrorAs(t, s.Validate(), &e, raw)
		assert.Equal(t, "settings::invalid_notifications", e.Key)
	}

	now := time.Now()
	for frequency, delay := range map[string]time.Duration{EmailSoon: 2 * time.Minute, EmailHourly: time.Hour, EmailDaily: 24 * time.Hour} {
		s := NotificationSettings{NoEmail: []NotificationType{NotificationEnded}, EmailFrequency: frequency}
		assert.Equal(t, now.Add(delay), *s.EmailAt(NotificationAsked, now), frequency)
		assert.Nil(t, s.EmailAt(NotificationEnded, now), frequency)
	}
	assert.Nil(t, NotificationSettings{EmailFrequency: EmailNever}.EmailAt(NotificationAsked, now))

	ctx := context.Background()
	store := NewSettingsStore(newTestDB(t, &Setting{}))
	require.NoError(t, store.SaveUser(ctx, 7, got))
	users, err := store.GetUsers(ctx, []int64{7, 8})
	require.NoError(t, err)
	assert.Equal(t, map[int64]UserSettings{7: got, 8: defaults}, users)
}

func TestUserSettingsValidate(t *testing.T) {
	for _, theme := range []string{ThemeLight, ThemeDark, ThemeSystem} {
		require.NoError(t, UserSettings{Theme: theme, Language: i18n.LangEn, Notifications: DefaultUserSettings().Notifications}.Validate())
	}
	require.Error(t, UserSettings{Theme: "", Language: i18n.LangZhCN}.Validate())
	require.Error(t, UserSettings{Theme: "purple", Language: i18n.LangZhCN}.Validate())
}

func TestUserSettings_Language(t *testing.T) {
	assert.Equal(t, i18n.LangEn, ParseUserSettings([]byte(`{"language":"en"}`), DefaultUserSettings()).Language)
	assert.Equal(t, i18n.LangZhCN, ParseUserSettings([]byte(`{"language":"it"}`), DefaultUserSettings()).Language)

	var e *i18n.Error
	require.ErrorAs(t, UserSettings{Theme: ThemeLight, Language: "it"}.Validate(), &e)
	assert.Equal(t, "settings::invalid_language", e.Key)
	require.ErrorAs(t, UserSettings{Theme: "pink", Language: i18n.LangZhCN}.Validate(), &e)
	assert.Equal(t, "settings::invalid_theme", e.Key)
}

func TestUserSettings_Apply(t *testing.T) {
	current := UserSettings{Theme: ThemeDark, Language: i18n.LangEn}
	language := i18n.LangZhCN
	assert.Equal(t, UserSettings{Theme: ThemeDark, Language: i18n.LangZhCN}, current.Apply(nil, &language, nil))
	theme := ThemeSystem
	assert.Equal(t, UserSettings{Theme: ThemeSystem, Language: i18n.LangEn}, current.Apply(&theme, nil, nil))
	notifications := NotificationSettings{EmailFrequency: EmailNever}
	want := NotificationSettings{Muted: []NotificationType{}, NoEmail: []NotificationType{}, EmailFrequency: EmailNever}
	assert.Equal(t, UserSettings{Theme: ThemeDark, Language: i18n.LangEn, Notifications: want}, current.Apply(nil, nil, &notifications))
}

func TestSystemSettingsValidate_Key(t *testing.T) {
	var e *i18n.Error
	require.ErrorAs(t, SystemSettings{SiteName: "Sayrud", PasswordMinLength: 3, SessionTTLDays: 30}.Validate(), &e)
	assert.Equal(t, "settings::password_min_length_range", e.Key)
	assert.Equal(t, []interface{}{PasswordMinLengthMin, PasswordMinLengthMax}, e.Args)
}

func TestSystemSettings_LoginNotice(t *testing.T) {
	defaults := DefaultSystemSettings()
	assert.Empty(t, defaults.LoginNotice)
	assert.Empty(t, ParseSystemSettings([]byte(`{}`), defaults).LoginNotice)

	got := ParseSystemSettings([]byte("{\"loginNotice\":\"  Scheduled maintenance\\nPlease try again later  \"}"), defaults)
	assert.Equal(t, "Scheduled maintenance\nPlease try again later", got.LoginNotice)
	assert.Empty(t, ParseSystemSettings([]byte(`{"loginNotice":"`+strings.Repeat("a", 501)+`"}`), defaults).LoginNotice)

	ok := defaults
	ok.LoginNotice = strings.Repeat("a", 500)
	require.NoError(t, ok.Validate())
	require.NoError(t, defaults.Validate())
	blank := defaults
	blank.LoginNotice = "  \n  "
	require.NoError(t, blank.Validate())

	tooLong := defaults
	tooLong.LoginNotice = strings.Repeat("a", 501)
	var e *i18n.Error
	require.ErrorAs(t, tooLong.Validate(), &e)
	assert.Equal(t, "settings::login_notice_length", e.Key)
	assert.Equal(t, []interface{}{LoginNoticeMaxLength}, e.Args)
}

func TestSettingValues(t *testing.T) {
	values, err := settingValues(UserSettings{Theme: ThemeDark, Language: i18n.LangEn})
	require.NoError(t, err)
	require.Equal(t, map[string]json.RawMessage{
		"theme":         json.RawMessage(`"dark"`),
		"language":      json.RawMessage(`"en"`),
		"notifications": json.RawMessage(`{"muted":null,"noEmail":null,"emailFrequency":""}`),
	}, values)

	require.JSONEq(t, `{"theme":"dark","other":1}`, string(settingsObject(map[string]json.RawMessage{
		"theme": json.RawMessage(`"dark"`),
		"other": json.RawMessage(`1`),
	})))
}

func TestAISettingsStore(t *testing.T) {
	ctx := context.Background()
	store := NewSettingsStore(newTestDB(t, &Setting{}))
	want := AISettings{Enabled: true, APIFormat: AIFormatMessages, BaseURL: "https://api.anthropic.com", Model: "test-model", SealedAPIKey: "sealed-key", TimeoutSeconds: 30}
	require.NoError(t, store.SaveAI(ctx, want))
	got, err := store.GetAI(ctx)
	require.NoError(t, err)
	require.Equal(t, want, *got)
}

func TestParseAISettings(t *testing.T) {
	defaults := DefaultAISettings()
	require.False(t, defaults.Configured())
	require.Equal(t, defaults, ParseAISettings(nil, defaults))
	require.Equal(t, defaults, ParseAISettings([]byte("not json"), defaults))

	got := ParseAISettings([]byte(`{"enabled":true,"baseURL":"http://127.0.0.1:11434/v1/","model":" qwen3 ","sealedAPIKey":"x","timeoutSeconds":90}`), defaults)
	require.Equal(t, AISettings{Enabled: true, APIFormat: AIFormatChatCompletions, BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen3", SealedAPIKey: "x", TimeoutSeconds: 90}, got, "the settings saved before there was a choice")
	require.True(t, got.Configured())

	require.Equal(t, AIFormatResponses, ParseAISettings([]byte(`{"apiFormat":"openai_responses"}`), defaults).APIFormat)
	got = ParseAISettings([]byte(`{"apiFormat":"telepathy","baseURL":"ftp://example.com","timeoutSeconds":9999}`), defaults)
	require.Equal(t, defaults.APIFormat, got.APIFormat)
	require.Equal(t, defaults.BaseURL, got.BaseURL)
	require.Equal(t, defaults.TimeoutSeconds, got.TimeoutSeconds)

	values, err := settingValues(aiSettingsRow{AI: got})
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.Contains(t, values, "ai")
}

func TestAISettingsValidate(t *testing.T) {
	require.NoError(t, AISettings{APIFormat: AIFormatChatCompletions, TimeoutSeconds: 60}.Validate())
	for _, format := range aiFormats {
		require.NoError(t, AISettings{Enabled: true, APIFormat: format, BaseURL: "https://api.example.com/v1", Model: "model", TimeoutSeconds: 60}.Validate())
	}
	for _, format := range []AIFormat{"", "telepathy"} {
		var e *i18n.Error
		require.ErrorAs(t, AISettings{APIFormat: format, TimeoutSeconds: 60}.Validate(), &e)
		assert.Equal(t, "ai::invalid_format", e.Key)
	}

	for _, tc := range []struct {
		s   AISettings
		key string
	}{
		{AISettings{BaseURL: "api.openai.com", TimeoutSeconds: 60}, "ai::invalid_base_url"},
		{AISettings{BaseURL: "https://u:p@api.openai.com/v1", TimeoutSeconds: 60}, "ai::invalid_base_url"},
		{AISettings{Enabled: true, Model: "m", TimeoutSeconds: 60}, "ai::base_url_required"},
		{AISettings{Enabled: true, BaseURL: "https://a.example.com/v1", Model: "  ", TimeoutSeconds: 60}, "ai::model_required"},
		{AISettings{Model: strings.Repeat("m", AIModelMaxLength+1), TimeoutSeconds: 60}, "ai::model_too_long"},
		{AISettings{TimeoutSeconds: 0}, "ai::invalid_timeout"},
		{AISettings{TimeoutSeconds: AITimeoutSecondsMax + 1}, "ai::invalid_timeout"},
	} {
		var e *i18n.Error
		tc.s.APIFormat = AIFormatChatCompletions
		require.ErrorAs(t, tc.s.Validate(), &e, "%+v", tc.s)
		assert.Equal(t, tc.key, e.Key, "%+v", tc.s)
	}
}

func TestMailSettings(t *testing.T) {
	ctx := context.Background()
	store := NewSettingsStore(newTestDB(t, &Setting{}))
	got, err := store.GetMail(ctx)
	require.NoError(t, err)
	require.Equal(t, DefaultMailSettings(), *got)
	require.NoError(t, got.Validate(), "nothing is required until enabled")

	ok := MailSettings{Enabled: true, Host: " smtp.example.com ", Port: 465, Security: "tls", Username: "sayrud", SealedPassword: "sealed", FromAddress: "sayrud@example.com ", FromName: "Sayrud\r\nBcc: x"}
	require.NoError(t, ok.Validate())
	require.NoError(t, store.SaveMail(ctx, ok))
	got, err = store.GetMail(ctx)
	require.NoError(t, err)
	assert.Equal(t, MailSettings{Enabled: true, Host: "smtp.example.com", Port: 465, Security: "tls", Username: "sayrud", SealedPassword: "sealed", FromAddress: "sayrud@example.com", FromName: "Sayrud Bcc: x"}, *got)

	for key, change := range map[string]func(s *MailSettings){
		"mail::too_long":         func(s *MailSettings) { s.Username = strings.Repeat("a", 256) },
		"mail::host_required":    func(s *MailSettings) { s.Host = " " },
		"mail::invalid_port":     func(s *MailSettings) { s.Port = 65536 },
		"mail::invalid_security": func(s *MailSettings) { s.Security = "ssl" },
		"mail::invalid_from":     func(s *MailSettings) { s.FromAddress = "Sayrud <sayrud@example.com>" },
	} {
		s := ok
		change(&s)
		var e *i18n.Error
		require.ErrorAs(t, s.Validate(), &e, key)
		assert.Equal(t, key, e.Key)
	}
}
