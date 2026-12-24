package notify

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/sso"
	"github.com/wuhan005/sayrud/internal/workflow"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	admin, err := gorm.Open(postgres.New(postgres.Config{DSN: "", PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	schema := "test_" + strings.ToLower(randstr.Hex(12))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		sqlDB, _ := admin.DB()
		_ = sqlDB.Close()
	})
	gormDB, err := gorm.Open(postgres.New(postgres.Config{DSN: "search_path=" + schema, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	t.Cleanup(func() {
		sqlDB, _ := gormDB.DB()
		_ = sqlDB.Close()
	})
	require.NoError(t, gormDB.AutoMigrate(&db.User{}, &db.Setting{}, &db.Project{}, &db.ProjectMember{}, &db.SLTable{}, &db.SLField{}, &db.SLRecord{},
		&db.SLRecordChange{}, &db.SLRecordComment{}, &db.SLChangeset{}, &db.SLView{}, &db.ProjectEventStream{}, &db.ProjectEvent{}, &db.Notification{}, &db.Workflow{}))
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	return gormDB
}

// mailbox is an SMTP server keeping the messages it accepts.
type mailbox struct {
	port     int
	password string

	mu       sync.Mutex
	messages []*mail.Message
}

func newMailbox(t *testing.T) *mailbox {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	m := &mailbox{port: ln.Addr().(*net.TCPAddr).Port, password: "hunter2"}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.serve(conn)
		}
	}()
	return m
}

func (m *mailbox) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reply := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	r := textproto.NewReader(bufio.NewReader(conn))
	reply("220 test")
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		switch verb, arg, _ := strings.Cut(line, " "); strings.ToUpper(verb) {
		case "EHLO":
			reply("250-test")
			reply("250 AUTH PLAIN")
		case "AUTH":
			if arg != "PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00sayrud\x00"+m.password)) {
				reply("535 bad credentials")
				continue
			}
			reply("235 ok")
		case "DATA":
			reply("354 go ahead")
			message, err := mail.ReadMessage(bufio.NewReader(r.DotReader()))
			if err != nil {
				return
			}
			m.mu.Lock()
			m.messages = append(m.messages, message)
			m.mu.Unlock()
			reply("250 ok")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

type fixture struct {
	t        *testing.T
	ctx      context.Context
	db       *gorm.DB
	hub      *collab.Hub
	settings db.SettingsStore
	project  *db.Project
	table    *db.SLTable
	ann, bot *db.User
	now      time.Time
}

// newFixture has the tasks of Ann, worked on by a bot. The emails are sent two minutes later.
func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, ctx: context.Background(), db: newTestDB(t)}
	f.hub, f.settings = collab.NewHub(f.db), db.NewSettingsStore(f.db)
	users := db.NewUsersStore(f.db)
	var err error
	f.ann, err = users.Create(f.ctx, db.CreateUserOptions{Email: "ann@example.com", UserName: "Ann"})
	require.NoError(t, err)
	f.bot, err = users.CreateBot(f.ctx, "Agent", f.ann.ID)
	require.NoError(t, err)
	f.project, err = db.NewProjectsStore(f.db).Create(f.ctx, db.CreateProjectOptions{OwnerUserID: f.ann.ID, Name: "Roadmap"})
	require.NoError(t, err)
	require.NoError(t, db.NewProjectMembersStore(f.db).Set(f.ctx, f.project.ID, f.bot.ID, db.ProjectRoleEditor))
	f.table, err = db.NewSLTablesStore(f.db).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Tasks"})
	require.NoError(t, err)
	option := func(uid, name string) map[string]interface{} {
		return map[string]interface{}{"uid": uid, "name": name, "color": "blue"}
	}
	for i, field := range []db.CreateSLFieldOptions{
		{UID: "fldTitle00", Label: "Title", Type: db.TextFieldType},
		{UID: "fldStage00", Label: "Stage", Type: db.SingleSelectFieldType, Role: db.FieldRoleStage,
			Metadata: map[string]interface{}{"options": []interface{}{option("optReview", "To review"), option("optEnded", "Ended")}}},
	} {
		field.SLTableID, field.Position = f.table.ID, i
		_, err := db.NewSLFieldsStore(f.db).Create(f.ctx, field)
		require.NoError(t, err)
	}
	system := db.DefaultSystemSettings()
	system.SiteName, system.ExternalURL = "Acme", "https://sayrud.example.com"
	require.NoError(t, f.settings.SaveSystem(f.ctx, system))
	f.saveMail(func(s *db.MailSettings) {})
	f.saveUser(i18n.LangEn, db.EmailSoon)
	f.now = time.Now().Add(3 * time.Minute)
	return f
}

func (f *fixture) saveMail(change func(s *db.MailSettings)) {
	f.t.Helper()
	sealed, err := sso.Seal([]byte("hunter2"))
	require.NoError(f.t, err)
	s := db.MailSettings{Enabled: true, Host: "127.0.0.1", Port: 25, Security: workflow.MailSecurityNone, Username: "sayrud", SealedPassword: sealed, FromAddress: "sayrud@example.com", FromName: "Acme"}
	change(&s)
	require.NoError(f.t, f.settings.SaveMail(f.ctx, s))
}

func (f *fixture) saveUser(language, frequency string) {
	f.t.Helper()
	s := db.DefaultUserSettings()
	s.Language, s.Notifications.EmailFrequency = language, frequency
	require.NoError(f.t, f.settings.SaveUser(f.ctx, f.ann.ID, s))
}

func (f *fixture) worker(channel Channel) *Worker {
	w := NewWorker(f.db, channel)
	w.Now = func() time.Time { return f.now }
	return w
}

// record returns the record with the title, which is created by Ann if it does not exist.
func (f *fixture) record(title string) *db.SLRecord {
	f.t.Helper()
	uid := "rec" + (title + "0000000")[:7]
	records, err := db.NewSLRecordsStore(f.db).ListByUIDs(f.ctx, f.table.ID, []string{uid})
	require.NoError(f.t, err)
	if len(records) == 0 {
		_, err = db.NewSLRecordsStore(f.db).Import(f.ctx, f.table.ID, db.ImportSLRecordsOptions{
			Writer: db.NewSLRecordWriter(f.ann.ID, 0), UIDs: []string{uid}, Data: []json.RawMessage{[]byte(fmt.Sprintf(`{"fldTitle00":%q}`, title))},
		})
		require.NoError(f.t, err)
		return f.record(title)
	}
	return records[0]
}

func (f *fixture) mention(title, body string) {
	f.t.Helper()
	_, err := f.hub.CreateComment(f.ctx, f.project, f.table, f.record(title), collab.Origin{UserID: f.bot.ID}, collab.CommentOptions{Body: fmt.Sprintf("<@%d> %s", f.ann.ID, body)})
	require.NoError(f.t, err)
}

func (f *fixture) report(title, body string, status db.ReportStatus) {
	f.t.Helper()
	_, err := f.hub.CreateReport(f.ctx, f.project, f.table, f.record(title), collab.Origin{UserID: f.bot.ID}, body, db.CommentReport{Status: status})
	require.NoError(f.t, err)
}

func TestEmails(t *testing.T) {
	f := newFixture(t)
	box := newMailbox(t)
	system, err := f.settings.GetSystem(f.ctx)
	require.NoError(t, err)
	system.NetworkAllowlist = []string{"127.0.0.1"}
	require.NoError(t, f.settings.SaveSystem(f.ctx, *system))
	f.saveMail(func(s *db.MailSettings) { s.Port = box.port })
	worker := f.worker(NewEmail(f.settings))
	receive := func() (subject, text string) {
		t.Helper()
		worked, err := worker.RunOnce(f.ctx)
		require.NoError(t, err)
		require.True(t, worked)
		box.mu.Lock()
		defer box.mu.Unlock()
		require.Len(t, box.messages, 1)
		message := box.messages[0]
		box.messages = nil
		assert.Equal(t, "ann@example.com", message.Header.Get("To"))
		assert.Equal(t, `"Acme" <sayrud@example.com>`, message.Header.Get("From"))
		subject, err = new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
		require.NoError(t, err)
		text = readBase64(t, message)
		return subject, text
	}

	f.report("login", "**Done**, see the\nrequest", db.ReportReady)
	subject, text := receive()
	assert.Equal(t, "[Acme] login · Waiting for you: To review", subject)
	base := fmt.Sprintf("https://sayrud.example.com/base/%s/%s?record=", f.project.UID, f.table.UID)
	footer := "Open the inbox: https://sayrud.example.com/inbox\nChoose what is emailed to you: https://sayrud.example.com/settings/preferences\n"
	assert.Equal(t, "login\nRoadmap / Tasks\n- Waiting for you: To review\n  **Done**, see the request\n"+base+"reclogin00\n\n"+footer, text)
	worked, err := worker.RunOnce(f.ctx)
	require.NoError(t, err)
	assert.False(t, worked, "only once")

	// The next ones come together, in the language of the user.
	f.saveUser(i18n.LangZhCN, db.EmailSoon)
	f.mention("search", "which index?")
	_, err = f.hub.Ask(f.ctx, f.project, f.table, f.record("search"), collab.Origin{UserID: f.bot.ID}, "Which plan?", db.AttentionInput{Options: []db.AttentionOption{{ID: "a", Title: "A"}, {ID: "b", Title: "B"}}})
	require.NoError(t, err)
	f.report("export", "merged", db.ReportEnded)
	subject, text = receive()
	assert.Equal(t, "[Acme] 收件箱里有 2 条记录", subject)
	assert.Equal(t, "search\nRoadmap / Tasks\n- Agent 向你提问\n  Which plan?\n- Agent 提到了你\n  @Ann which index?\n"+base+"recsearch0\n\n"+
		"export\nRoadmap / Tasks\n- 任务已结束\n  merged\n"+base+"recexport0\n\n"+
		"打开收件箱：https://sayrud.example.com/inbox\n选择哪些通知发邮件：https://sayrud.example.com/settings/preferences\n", text)

	// The wrong password is reported, and tried again after the settings are fixed.
	f.saveMail(func(s *db.MailSettings) { s.Port, s.Username = box.port, "someone" })
	f.mention("login", "again")
	worked, err = worker.RunOnce(f.ctx)
	assert.True(t, worked)
	assert.ErrorContains(t, err, "SMTP authentication failed")
	f.saveMail(func(s *db.MailSettings) { s.Port = box.port })
	f.now = f.now.Add(rejectedDelay)
	_, text = receive()
	assert.Contains(t, text, "@Ann again")
}

func readBase64(t *testing.T, message *mail.Message) string {
	t.Helper()
	assert.Equal(t, "base64", message.Header.Get("Content-Transfer-Encoding"))
	raw := new(strings.Builder)
	_, err := bufio.NewReader(message.Body).WriteTo(raw)
	require.NoError(t, err)
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(raw.String(), "\n", ""))
	require.NoError(t, err)
	return string(text)
}

// fakeChannel keeps the titles of the digests, or fails.
type fakeChannel struct {
	off  bool
	err  error
	sent []string
}

func (c *fakeChannel) Ready(context.Context) (bool, error) {
	return !c.off, nil
}

func (c *fakeChannel) Send(_ context.Context, d *Digest) error {
	if c.err != nil {
		return c.err
	}
	titles := lo.Map(d.Items, func(item *Item, _ int) string { return item.Title })
	if d.More > 0 {
		titles = append(titles, fmt.Sprintf("+%d", d.More))
	}
	c.sent = append(c.sent, strings.Join(titles, ","))
	return nil
}

func TestWorker(t *testing.T) {
	f := newFixture(t)
	channel := &fakeChannel{}
	worker := f.worker(channel)
	sent := func() []string {
		worker.sendDue(f.ctx)
		list := channel.sent
		channel.sent = nil
		return list
	}
	assert.Empty(t, sent())

	// Nothing is claimed until the channel is ready, and nothing is sent of what has been seen by then.
	channel.off = true
	f.mention("login", "hi")
	f.mention("search", "hi")
	assert.Empty(t, sent())
	channel.off = false
	_, err := db.NewNotificationsStore(f.db).Close(f.ctx, db.CloseNotificationsOptions{UserID: f.ann.ID, SLRecordID: f.record("login").ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"search"}, sent())
	assert.Empty(t, sent())

	// The hourly ones wait for an hour since the first.
	f.saveUser(i18n.LangEn, db.EmailHourly)
	f.mention("login", "hi")
	assert.Empty(t, sent())
	f.now = f.now.Add(time.Hour)
	assert.Equal(t, []string{"login"}, sent(), "search has been sent")

	// A temporary failure is tried again soon, a rejection later, and one which may have been sent never.
	for name, tc := range map[string]struct {
		err   error
		delay time.Duration
	}{
		"temporary": {&workflow.ActionError{Message: "refused", Transient: true}, retryDelay},
		"internal":  {errors.New("no connection"), retryDelay},
		"rejected":  {&workflow.ActionError{Message: "refused"}, rejectedDelay},
		"uncertain": {&workflow.ActionError{Message: "timeout", Uncertain: true}, 0},
	} {
		f.mention("login", name)
		f.now = time.Now().Add(2 * time.Hour)
		channel.err = tc.err
		worked, err := worker.RunOnce(f.ctx)
		assert.True(t, worked, name)
		assert.ErrorIs(t, err, tc.err, name)
		channel.err = nil
		if tc.delay == 0 {
			f.now = f.now.Add(24 * time.Hour)
			assert.Empty(t, sent(), name)
			continue
		}
		f.now = f.now.Add(tc.delay - time.Second)
		assert.Empty(t, sent(), name)
		f.now = f.now.Add(time.Second)
		assert.Equal(t, []string{"login"}, sent(), name)
	}

	// Too old to matter, or nobody to tell.
	f.mention("login", "old")
	f.now = time.Now().Add(expiresAfter)
	assert.Empty(t, sent())
	f.now = time.Now().Add(2 * time.Hour)
	assert.Empty(t, sent(), "given up")
	f.mention("login", "deleted")
	require.NoError(t, db.NewSLRecordsStore(f.db).DeleteByID(f.ctx, f.record("login").ID, db.SLRecordWriter{}))
	assert.Empty(t, sent())
	f.mention("search", "disabled")
	require.NoError(t, f.db.Model(f.ann).Update("disabled_at", time.Now()).Error)
	assert.Empty(t, sent())
	require.NoError(t, f.db.Model(f.ann).Update("disabled_at", nil).Error)
	assert.Empty(t, sent(), "settled as well")

	for i := range maxItems + 2 {
		f.mention(fmt.Sprintf("many%02d", i), "hi")
	}
	list := sent()
	require.Len(t, list, 1)
	assert.Contains(t, list[0], "many21,many20,")
	assert.True(t, strings.HasSuffix(list[0], ",many02,+2"), list[0])

	f.now = time.Now().Add(openRetention + time.Hour)
	worker.Prune(f.ctx)
	var left int64
	require.NoError(t, f.db.Model(&db.Notification{}).Count(&left).Error)
	assert.Zero(t, left)
}
