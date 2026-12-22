package engine

import (
	"strings"
	"sync"
	"time"

	"github.com/gocql/gocql"
	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/crypto/ssh"
)

// sharedClients keeps one driver client per saved connection for the
// engines without database/sql (MongoDB, Cassandra, Redis/Valkey,
// Elasticsearch), as database/sql keeps
// a pool per SQL connection. A client opens its own connections, negotiates
// TLS and authenticates; doing that for every request costs several round
// trips (and an SSH handshake through a tunnel) each time. The key starts
// with poolKey, so an edited password, host, TLS or SSH setting gets a new
// client; Invalidate drops a deleted or edited connection's clients and a
// client unused for sharedClientIdle is closed.
type sharedClients[T any] struct {
	mu      sync.Mutex
	entries map[string]*sharedClient[T]
	reaping bool
	close   func(T)
}

const sharedClientIdle = 5 * time.Minute

type sharedClient[T any] struct {
	value    T
	tunnel   *ssh.Client
	users    int
	lastUsed time.Time
	retired  bool
}

func newSharedClients[T any](close func(T)) *sharedClients[T] {
	return &sharedClients[T]{entries: map[string]*sharedClient[T]{}, close: close}
}

var (
	mongoClients         = newSharedClients(closeMongo)
	cassandraClients     = newSharedClients(func(session *gocql.Session) { session.Close() })
	redisClients         = newSharedClients(func(client *goredis.Client) { _ = client.Close() })
	elasticsearchClients = newSharedClients(func(shared *sharedElasticsearch) { shared.transport.CloseIdleConnections() })
)

func invalidateSharedClients(connectionID string) {
	mongoClients.invalidate(connectionID)
	cassandraClients.invalidate(connectionID)
	redisClients.invalidate(connectionID)
	elasticsearchClients.invalidate(connectionID)
}

func (c *sharedClients[T]) closeEntry(e *sharedClient[T]) {
	c.close(e.value)
	if e.tunnel != nil {
		_ = e.tunnel.Close()
	}
}

// checkout returns the cached client for key, opening one with open when
// there is none or the cached one's SSH tunnel no longer answers. The
// returned release must be called once the caller is done with the client.
func (c *sharedClients[T]) checkout(key string, open func() (T, *ssh.Client, error)) (T, func(), error) {
	c.mu.Lock()
	entry := c.entries[key]
	c.mu.Unlock()
	if entry != nil && entry.tunnel != nil && !tunnelAlive(entry.tunnel) {
		c.mu.Lock()
		if c.entries[key] == entry {
			c.retireLocked(key, entry)
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	entry = c.entries[key]
	if entry == nil {
		// Opening can dial an SSH tunnel, so it runs unlocked; if another
		// request opened the same client meanwhile, that one is kept.
		c.mu.Unlock()
		value, tunnel, err := open()
		if err != nil {
			var zero T
			return zero, nil, err
		}
		opened := &sharedClient[T]{value: value, tunnel: tunnel}
		c.mu.Lock()
		if entry = c.entries[key]; entry == nil {
			entry = opened
			c.entries[key] = entry
		} else {
			go c.closeEntry(opened)
		}
		if !c.reaping {
			c.reaping = true
			time.AfterFunc(sharedClientIdle, c.reap)
		}
	}
	// Counted under the lock that found it, so the reaper cannot close it
	// between lookup and use.
	entry.users++
	entry.lastUsed = time.Now()
	c.mu.Unlock()
	var once sync.Once
	return entry.value, func() { once.Do(func() { c.release(entry) }) }, nil
}

func (c *sharedClients[T]) release(entry *sharedClient[T]) {
	c.mu.Lock()
	entry.users--
	entry.lastUsed = time.Now()
	closeNow := entry.retired && entry.users == 0
	c.mu.Unlock()
	if closeNow {
		c.closeEntry(entry)
	}
}

// retireLocked removes entry from the cache; it is closed now if unused,
// otherwise by its last user's release. The caller holds c.mu.
func (c *sharedClients[T]) retireLocked(key string, entry *sharedClient[T]) {
	delete(c.entries, key)
	entry.retired = true
	if entry.users == 0 {
		go c.closeEntry(entry)
	}
}

// invalidate drops every client of a saved connection.
func (c *sharedClients[T]) invalidate(connectionID string) {
	prefix := connectionID + "|"
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.entries {
		if strings.HasPrefix(key, prefix) {
			c.retireLocked(key, entry)
		}
	}
}

func (c *sharedClients[T]) reap() {
	c.reapIdle(time.Now())
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		c.reaping = false
		return
	}
	time.AfterFunc(sharedClientIdle, c.reap)
}

func (c *sharedClients[T]) reapIdle(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.entries {
		if entry.users == 0 && now.Sub(entry.lastUsed) >= sharedClientIdle {
			c.retireLocked(key, entry)
		}
	}
}

// tunnelAlive asks the SSH server for a keepalive reply; a tunnel whose
// server went away fails at once instead of at the next dial's timeout.
func tunnelAlive(tunnel *ssh.Client) bool {
	done := make(chan bool, 1)
	go func() {
		_, _, err := tunnel.SendRequest("keepalive@openssh.com", true, nil)
		done <- err == nil
	}()
	select {
	case alive := <-done:
		return alive
	case <-time.After(5 * time.Second):
		return false
	}
}
