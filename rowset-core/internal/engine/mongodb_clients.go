package engine

import (
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/ssh"
)

// mongoClients keeps one driver client per saved connection, as database/sql
// keeps a pool per SQL connection. A client opens its own connection pool,
// negotiates TLS and authenticates; doing that for every request costs
// several round trips (and an SSH handshake through a tunnel) each time.
// The key is poolKey, so an edited password, host, TLS or SSH setting gets
// a new client; Invalidate drops a deleted or edited connection's clients
// and a client unused for mongoClientIdle is closed.
var mongoClients = &mongoClientCache{entries: map[string]*mongoClientEntry{}}

const mongoClientIdle = 5 * time.Minute

type mongoClientCache struct {
	mu      sync.Mutex
	entries map[string]*mongoClientEntry
	reaping bool
}

type mongoClientEntry struct {
	client   *mongo.Client
	tunnel   *ssh.Client
	users    int
	lastUsed time.Time
	retired  bool
}

func (e *mongoClientEntry) close() {
	closeMongo(e.client)
	if e.tunnel != nil {
		_ = e.tunnel.Close()
	}
}

// checkout returns the cached client for key, opening one with open when
// there is none or the cached one's SSH tunnel no longer answers. The
// returned release must be called once the caller is done with the client.
func (c *mongoClientCache) checkout(key string, open func() (*mongo.Client, *ssh.Client, error)) (*mongo.Client, func(), error) {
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
		client, tunnel, err := open()
		if err != nil {
			return nil, nil, err
		}
		opened := &mongoClientEntry{client: client, tunnel: tunnel}
		c.mu.Lock()
		if entry = c.entries[key]; entry == nil {
			entry = opened
			c.entries[key] = entry
		} else {
			go opened.close()
		}
		if !c.reaping {
			c.reaping = true
			time.AfterFunc(mongoClientIdle, c.reap)
		}
	}
	// Counted under the lock that found it, so the reaper cannot close it
	// between lookup and use.
	entry.users++
	entry.lastUsed = time.Now()
	c.mu.Unlock()
	var once sync.Once
	return entry.client, func() { once.Do(func() { c.release(entry) }) }, nil
}

func (c *mongoClientCache) release(entry *mongoClientEntry) {
	c.mu.Lock()
	entry.users--
	entry.lastUsed = time.Now()
	closeNow := entry.retired && entry.users == 0
	c.mu.Unlock()
	if closeNow {
		entry.close()
	}
}

// retireLocked removes entry from the cache; it is closed now if unused,
// otherwise by its last user's release. The caller holds c.mu.
func (c *mongoClientCache) retireLocked(key string, entry *mongoClientEntry) {
	delete(c.entries, key)
	entry.retired = true
	if entry.users == 0 {
		go entry.close()
	}
}

// invalidate drops every client of a saved connection.
func (c *mongoClientCache) invalidate(connectionID string) {
	prefix := connectionID + "|"
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.entries {
		if strings.HasPrefix(key, prefix) {
			c.retireLocked(key, entry)
		}
	}
}

func (c *mongoClientCache) reap() {
	c.reapIdle(time.Now())
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		c.reaping = false
		return
	}
	time.AfterFunc(mongoClientIdle, c.reap)
}

func (c *mongoClientCache) reapIdle(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.entries {
		if entry.users == 0 && now.Sub(entry.lastUsed) >= mongoClientIdle {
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
