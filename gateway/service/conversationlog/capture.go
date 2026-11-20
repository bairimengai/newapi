// Package conversationlog retains bounded upstream HTTP exchanges in Redis.
package conversationlog

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const maxBody = 256 << 10
const prefix = "new-api:conversation:v1:"
const deletedPrefix = "new-api:conversation-deleted:v1:"
const sizes = "new-api:conversation-index:v1:sizes"
const order = "new-api:conversation-index:v1:order"
const total = "new-api:conversation-index:v1:total"
const maxStoredBytes = 16 << 20

var retention = time.Duration(max(0, min(1440, common.GetEnvOrDefault("CONVERSATION_LOG_TTL_MINUTES", 0)))) * time.Minute

func Enabled() bool { return retention > 0 && common.RDB != nil }

type Body struct {
	Text    string `json:"text"`
	Partial bool   `json:"partial"`
}

type Exchange struct {
	ID       string `json:"id"`
	Channel  int    `json:"channel"`
	Model    string `json:"model"`
	Status   int    `json:"status"`
	Request  Body   `json:"request"`
	Response Body   `json:"response"`
}

// Close may run concurrently with Read when an upstream stream is cancelled.
type capturedBody struct {
	io.ReadCloser
	mu     sync.Mutex
	data   []byte
	seen   int64
	length int64
	eof    bool
	finish func()
	once   sync.Once
}

func (b *capturedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	b.data = append(b.data, p[:min(n, maxBody-len(b.data))]...)
	b.seen += int64(n)
	if err == io.EOF {
		b.eof = true
	}
	b.mu.Unlock()
	if err != nil && b.finish != nil {
		b.once.Do(b.finish)
	}
	return n, err
}

func (b *capturedBody) Close() error {
	err := b.ReadCloser.Close()
	if b.finish != nil {
		b.once.Do(b.finish)
	}
	return err
}

func (b *capturedBody) snapshot() Body {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Body{Text: string(b.data), Partial: b.seen > maxBody || (!b.eof && (b.length <= 0 || b.length != b.seen))}
}

func Do(client *http.Client, req *http.Request, id string, channel int, model string) (*http.Response, error) {
	if !Enabled() || id == "" || req.Body == nil || req.Header.Get("Content-Encoding") != "" {
		return client.Do(req)
	}
	request := &capturedBody{ReadCloser: req.Body, length: req.ContentLength}
	req.Body = request
	resp, err := client.Do(req)
	entry := Exchange{ID: common.NewRequestId(), Channel: channel, Model: model}
	var response *capturedBody
	save := func() {
		entry.Request = request.snapshot()
		if response != nil {
			entry.Response = response.snapshot()
		}
		data, e := common.Marshal(entry)
		if e == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			key := prefix + id
			e = appendExchange.Run(ctx, common.RDB, []string{key, deletedPrefix + id, sizes, order, total}, data, int64(retention/time.Second), time.Now().UnixMilli(), maxStoredBytes).Err()
		}
		if e != nil {
			common.SysError("Failed to save conversation log")
		}
	}
	if err != nil {
		save()
		return resp, err
	}
	entry.Status = resp.StatusCode
	media, _, _ := strings.Cut(strings.ToLower(resp.Header.Get("Content-Type")), ";")
	if resp.Body == nil || resp.Header.Get("Content-Encoding") != "" || !(media == "" || strings.HasPrefix(media, "text/") || strings.Contains(media, "json")) {
		entry.Response.Partial = true
		save()
		return resp, nil
	}
	response = &capturedBody{ReadCloser: resp.Body, length: resp.ContentLength, finish: save}
	resp.Body = response
	return resp, nil
}

// A deletion marker prevents an outstanding retry from recreating a cleared log.
var appendExchange = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) ~= 0 then return 0 end
local used = tonumber(redis.call('GET', KEYS[5]) or '0')
local previous = tonumber(redis.call('HGET', KEYS[3], KEYS[1]) or '0')
local bytes = previous
if redis.call('EXISTS', KEYS[1]) == 0 then bytes = 0 end
if redis.call('LLEN', KEYS[1]) >= 8 then
 bytes = bytes - string.len(redis.call('LINDEX', KEYS[1], 0))
end
bytes = bytes + string.len(ARGV[1])
used = used - previous + bytes
redis.call('RPUSH', KEYS[1], ARGV[1])
redis.call('LTRIM', KEYS[1], -8, -1)
redis.call('EXPIRE', KEYS[1], ARGV[2])
redis.call('HSET', KEYS[3], KEYS[1], bytes)
redis.call('ZADD', KEYS[4], ARGV[3], KEYS[1])
while used > tonumber(ARGV[4]) or redis.call('ZCARD', KEYS[4]) > 4096 do
 local oldest = redis.call('ZRANGE', KEYS[4], 0, 0)[1]
 if not oldest then break end
 used = used - tonumber(redis.call('HGET', KEYS[3], oldest) or '0')
 redis.call('DEL', oldest)
 redis.call('ZREM', KEYS[4], oldest)
 redis.call('HDEL', KEYS[3], oldest)
end
redis.call('SET', KEYS[5], used, 'EX', 86400)
redis.call('EXPIRE', KEYS[3], 86400)
redis.call('EXPIRE', KEYS[4], 86400)
return 1`)

var clearExchange = redis.NewScript(`
if redis.call('DEL', KEYS[1]) > 0 then
 redis.call('SET', KEYS[2], '1', 'EX', 86400)
 local bytes = redis.call('HGET', KEYS[3], KEYS[1])
 if bytes and redis.call('EXISTS', KEYS[5]) == 1 then redis.call('DECRBY', KEYS[5], bytes) end
 redis.call('HDEL', KEYS[3], KEYS[1])
 redis.call('ZREM', KEYS[4], KEYS[1])
end
return 1`)

func Clear(ctx context.Context, id string) error {
	if common.RDB == nil {
		return nil
	}
	key := prefix + id
	return clearExchange.Run(ctx, common.RDB, []string{key, deletedPrefix + id, sizes, order, total}).Err()
}

func Lookup(ctx context.Context, id string) ([]Exchange, error) {
	rows := []Exchange{}
	if common.RDB == nil {
		return rows, nil
	}
	data, err := common.RDB.LRange(ctx, prefix+id, 0, -1).Result()
	if err != nil {
		return nil, err
	}
	for _, raw := range data {
		var row Exchange
		if err := common.UnmarshalJsonStr(raw, &row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}
