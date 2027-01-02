package collab

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gorilla/websocket"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"github.com/thanhpk/randstr"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = 25 * time.Second
	maxMessageSize = 8 << 20
	sendBufferSize = 256
)

// upgrader uses the default same-origin check of gorilla, so other sites can not connect with the session cookie of the user.
var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
}

// Identity is a signed-in collaborator or a read-only public visitor.
type Identity struct {
	UserID       int64
	MemberID     string
	Name         string
	Color        string
	AvatarURL    string
	IsBot        bool
	UpdatedAt    time.Time
	Role         db.ProjectRole
	Share        *ShareSession
	SessionToken string
}

// Client is a WebSocket connection of a project, or of a user without a project, see ServeUser.
type Client struct {
	hub          *Hub
	conn         *websocket.Conn
	project      *db.Project
	projectUID   string
	userID       int64
	locale       i18n.Locale
	out          chan []byte
	closeOnce    sync.Once
	outMu        sync.RWMutex
	outClosed    bool
	share        *ShareSession
	sessionToken string

	mu              sync.Mutex
	member          Member
	role            db.ProjectRole
	avatarUpdatedAt time.Time
	closeStatus     int
	tables          map[string]*db.SLTable
}

// Serve upgrades the request to WebSocket and serves the connection until it is closed.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, project *db.Project, identity Identity, locale i18n.Locale) error {
	h.mu.Lock()
	draining := h.draining
	h.mu.Unlock()

	if draining || !h.ClusterReady() {
		http.Error(w, "Service restarting", http.StatusServiceUnavailable)
		return nil
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return errors.Wrap(err, "upgrade")
	}

	c := &Client{
		hub:          h,
		conn:         conn,
		project:      project,
		projectUID:   project.UID,
		userID:       identity.UserID,
		locale:       locale,
		out:          make(chan []byte, sendBufferSize),
		share:        identity.Share,
		sessionToken: identity.SessionToken,
		member: Member{
			ClientID:  "cli" + randstr.String(12),
			MemberID:  identity.MemberID,
			Name:      identity.Name,
			Color:     identity.Color,
			AvatarURL: identity.AvatarURL,
			IsBot:     identity.IsBot,
		},
		role:            identity.Role,
		avatarUpdatedAt: identity.UpdatedAt,
		tables:          make(map[string]*db.SLTable),
	}

	if !h.register(c) {
		_ = conn.Close()
		return nil
	}

	go c.writePump()

	// Authentication may have read the profile before an avatar update that finished before registration.
	if identity.Share == nil {
		users := db.Users
		if h.db != nil {
			users = db.NewUsersStore(h.db)
		}
		if user, err := users.GetByID(r.Context(), identity.UserID); err != nil {
			logrus.WithContext(r.Context()).WithError(err).Warn("Failed to refresh collaborator avatar")
		} else {
			var avatarURL string
			if user.AvatarFileUID != "" {
				avatarURL = "/_/avatars/" + user.AvatarFileUID
			}

			h.UpdateUserAvatar(user.ID, avatarURL, user.UpdatedAt)
		}
	}

	c.readPump(r.Context())
	h.unregister(c)
	return nil
}

// userRoom is the key of the connections of the user without a project, which no project UID equals.
func userRoom(userID int64) string {
	return "user:" + strconv.FormatInt(userID, 10)
}

// personal reports whether it is a connection of the user without a project.
func (c *Client) personal() bool {
	return c.projectUID == userRoom(c.userID)
}

// ServeUser upgrades the request to WebSocket and serves the connection until it is closed. It only tells the user of its own notifications, in any project.
func (h *Hub) ServeUser(w http.ResponseWriter, r *http.Request, userID int64, sessionToken string, locale i18n.Locale) error {
	h.mu.Lock()
	draining := h.draining
	h.mu.Unlock()
	if draining || !h.ClusterReady() {
		http.Error(w, "Service restarting", http.StatusServiceUnavailable)
		return nil
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return errors.Wrap(err, "upgrade")
	}
	c := &Client{
		hub:          h,
		conn:         conn,
		projectUID:   userRoom(userID),
		userID:       userID,
		locale:       locale,
		out:          make(chan []byte, sendBufferSize),
		sessionToken: sessionToken,
		member:       Member{ClientID: "cli" + randstr.String(12)},
		tables:       map[string]*db.SLTable{},
	}
	if !h.register(c) {
		_ = conn.Close()
		return nil
	}
	go c.writePump()
	c.readPump(r.Context())
	h.unregister(c)
	return nil
}

func (c *Client) close() {
	c.closeOnce.Do(func() {
		c.outMu.Lock()
		defer c.outMu.Unlock()

		c.outClosed = true
		close(c.out)
	})
}

// send queues the message, the slow client whose buffer is full is disconnected, and it will catch up after reconnecting.
func (c *Client) send(message []byte) {
	c.outMu.RLock()
	if c.outClosed {
		c.outMu.RUnlock()
		return
	}

	sent := false
	select {
	case c.out <- message:
		sent = true
	default:
	}
	c.outMu.RUnlock()

	if !sent {
		c.close()
	}
}

func (c *Client) presence() Member {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.member
}

func (c *Client) subscribe(tableUID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.tables[tableUID]; !ok {
		c.tables[tableUID] = nil
	}
}

func (c *Client) subscribed(tableUID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.tables[tableUID]
	return ok
}

func (c *Client) subscribedTable(tableUID string) *db.SLTable {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tables[tableUID]
}

func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.out:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.mu.Lock()
				code := c.closeStatus
				c.mu.Unlock()
				if code == 0 {
					code = websocket.CloseNormalClosure
				}
				_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""))
				return
			}
			if c.share != nil {
				ctx, cancel := context.WithTimeout(context.Background(), writeWait)
				var allowed bool
				message, allowed = c.sharedMessage(ctx, message)
				cancel()
				if !allowed {
					_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
					_ = c.conn.WriteMessage(websocket.TextMessage, newMessage(MessageShareChanged, 0, nil))
					return
				}
				if message == nil {
					continue
				}
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-ticker.C:
			if c.share == nil && c.hub.db != nil {
				ctx, cancel := context.WithTimeout(context.Background(), writeWait)
				allowed := c.refreshAccess(ctx)
				cancel()
				if !allowed {
					// Drain the closed queue to deliver the notification and close frame.
					continue
				}
			}
			if c.share != nil {
				ctx, cancel := context.WithTimeout(context.Background(), writeWait)
				_, err := c.share.root(ctx, c.project.ID)
				cancel()
				if err != nil {
					_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
					_ = c.conn.WriteMessage(websocket.TextMessage, newMessage(MessageShareChanged, 0, nil))
					return
				}
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *Client) readPump(ctx context.Context) {
	defer func() {
		c.close()
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))

		var message Message
		if err := json.Unmarshal(raw, &message); err != nil {
			c.send(newMessage(MessageError, 0, errorData{Message: c.tr("collab::invalid_message")}))
			continue
		}
		c.handle(ctx, message)
	}
}

func (c *Client) handle(ctx context.Context, message Message) {
	if c.share == nil && c.hub.db != nil && !c.refreshAccess(ctx) {
		return
	}

	replyError := func(key string) {
		c.send(newMessage(MessageError, message.ReqID, errorData{Message: c.tr(key)}))
	}

	if c.personal() && message.Type != MessagePing {
		replyError("collab::unsupported_message")
		return
	}

	var shareRoot *db.SLTable
	if c.share != nil {
		var err error
		shareRoot, err = c.share.root(ctx, c.project.ID)
		if err != nil {
			c.send(newMessage(MessageShareChanged, 0, nil))
			c.close()
			return
		}
	}

	switch message.Type {
	case MessagePing:
		revisions, err := c.revisions(ctx)
		if err != nil {
			replyError("common::internal_error")
			return
		}
		c.send(newMessage(MessagePong, message.ReqID, map[string]interface{}{"revisions": revisions}))

	case MessageSubscribe:
		var data subscribeData
		if err := json.Unmarshal(message.Data, &data); err != nil {
			replyError("collab::invalid_message")
			return
		}

		tables := db.SLTables
		if c.hub.db != nil {
			tables = db.NewSLTablesStore(c.hub.db)
		}
		table, err := tables.GetByUID(ctx, data.TableUID)
		if err != nil || table.ProjectID != c.project.ID || (shareRoot != nil && !sharedTableAllowed(ctx, shareRoot, data.TableUID)) {
			replyError("collab::table_not_found")
			return
		}

		rev, err := c.hub.subscribe(ctx, c, table)
		if err != nil {
			logrus.WithContext(ctx).WithError(err).Error("Failed to subscribe table")
			replyError("common::internal_error")
			return
		}

		c.mu.Lock()
		c.tables[table.UID] = table
		c.mu.Unlock()

		c.send(newMessage(MessageSubscribed, message.ReqID, subscribedData{TableUID: table.UID, Rev: rev}))

	case MessageUnsubscribe:
		var data subscribeData
		if err := json.Unmarshal(message.Data, &data); err != nil {
			replyError("collab::invalid_message")
			return
		}
		c.mu.Lock()
		delete(c.tables, data.TableUID)
		c.mu.Unlock()

	case MessageUserChanges:
		var data userChangesData
		if err := json.Unmarshal(message.Data, &data); err != nil {
			replyError("collab::invalid_message")
			return
		}
		c.commit(ctx, message.ReqID, data)

	case MessagePresence:
		var data presenceData
		if err := json.Unmarshal(message.Data, &data); err != nil {
			replyError("collab::invalid_message")
			return
		}
		if shareRoot != nil && !sharedTableAllowed(ctx, shareRoot, data.TableUID) {
			replyError("collab::table_not_found")
			return
		}
		c.mu.Lock()
		c.member.TableUID = data.TableUID
		c.member.ViewUID = data.ViewUID
		c.member.RecordUID = data.RecordUID
		c.member.FieldUID = data.FieldUID
		c.mu.Unlock()
		c.hub.broadcastMembers(c.projectUID)

	default:
		replyError("collab::unsupported_message")
	}
}

func (c *Client) commit(ctx context.Context, reqID int64, data userChangesData) {
	reject := func(key string, args ...interface{}) {
		c.send(newMessage(MessageRejectCommit, reqID, rejectCommitData{TableUID: data.TableUID, Signature: data.Signature, Message: c.tr(key, args...)}))
	}

	c.mu.Lock()
	role := c.role
	c.mu.Unlock()
	if !role.AtLeast(db.ProjectRoleEditor) || c.share != nil {
		reject("collab::no_edit_permission")
		return
	}

	table := c.subscribedTable(data.TableUID)
	if table == nil {
		reject("collab::subscribe_first")
		return
	}
	if data.Signature == "" {
		reject("collab::signature_required")
		return
	}
	for _, operation := range data.Operations {
		for _, action := range operation.Actions {
			if action.Action == ActionDirty {
				reject("collab::unsupported_action", ActionDirty)
				return
			}
		}
	}

	err := c.hub.Commit(ctx, c.project, table, c, data.Signature, data.Operations, func(result CommitResult) {
		c.send(newMessage(MessageAcceptCommit, reqID, acceptCommitData{TableUID: table.UID, Rev: result.Rev, Signature: data.Signature}))
	})
	if err != nil {
		var operationErr *OperationError
		if errors.As(err, &operationErr) {
			reject(operationErr.Key, operationErr.Args...)
			return
		}
		logrus.WithContext(ctx).WithError(err).WithField("tableUID", table.UID).Error("Failed to commit changeset")
		// Preserve pending edits for resubmission with the same signature after reconnecting.
		c.mu.Lock()
		c.closeStatus = websocket.CloseTryAgainLater
		c.mu.Unlock()
		c.close()
	}
}

// tr translates the message key in the language of the connection, the MessageKey arguments are translated as well.
func (c *Client) tr(key string, args ...interface{}) string {
	if c.locale == nil {
		return key
	}

	args = append([]interface{}(nil), args...)
	for i, arg := range args {
		switch value := arg.(type) {
		case MessageKey:
			args[i] = c.locale.Translate(string(value))
		case i18n.LocalText:
			args[i] = value.In(c.locale.Lang())
		}
	}
	return c.locale.Translate(key, args...)
}

// MessageKey is an argument of a message which is a message key itself, e.g. the label of a built-in form item.
type MessageKey string

// boolText returns the text of the checkbox value in the language of the connection, or Simplified Chinese without a sender.
func (c *Client) boolText(v bool) string {
	if c == nil {
		return lo.Ternary(v, "是", "否")
	}
	return c.tr(lo.Ternary(v, "common::yes", "common::no"))
}
