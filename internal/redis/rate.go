package redis

import (
	"context"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/redis/go-redis/v9"
)

// CountInWindow counts one more in the current fixed window of the key across the server instances,
// and returns the count and how long the window lasts. window is in whole seconds.
func CountInWindow(ctx context.Context, client *redis.Client, key string, window time.Duration) (int64, time.Duration, error) {
	seconds := int64(window / time.Second)
	now := time.Now().Unix()
	key += ":" + strconv.FormatInt(now/seconds, 10)
	// INCR and EXPIRE run in one transaction so that a counter never lives without a TTL.
	var incr *redis.IntCmd
	if _, err := client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		incr = pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, window)
		return nil
	}); err != nil {
		return 0, 0, errors.Wrap(err, "count")
	}
	return incr.Val(), time.Duration(seconds-now%seconds) * time.Second, nil
}

var _ MCPCallsStore = (*mcpCalls)(nil)

// MCPCalls is the default instance of the MCPCallsStore.
var MCPCalls MCPCallsStore

// MCPCallsStore counts the MCP tool calls of the users.
type MCPCallsStore interface {
	// Count counts a tool call of the user, and returns the calls in the current minute and how long the minute lasts.
	Count(ctx context.Context, userID int64) (int64, time.Duration, error)
}

func NewMCPCallsStore(client *redis.Client) MCPCallsStore {
	return &mcpCalls{client}
}

type mcpCalls struct {
	// Client is the Redis connection the store operates on.
	*redis.Client
}

func (db *mcpCalls) Count(ctx context.Context, userID int64) (int64, time.Duration, error) {
	return CountInWindow(ctx, db.Client, "mcp:calls:"+strconv.FormatInt(userID, 10), time.Minute)
}
