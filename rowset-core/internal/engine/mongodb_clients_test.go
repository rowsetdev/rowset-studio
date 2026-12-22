package engine

import (
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/ssh"
)

// The driver connects lazily, so these clients never touch the network.
func lazyMongo(t *testing.T) *mongo.Client {
	t.Helper()
	client, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestMongoClientsAreSharedPerConnectionSetting(t *testing.T) {
	cache := &mongoClientCache{entries: map[string]*mongoClientEntry{}}
	opened := 0
	open := func() (*mongo.Client, *ssh.Client, error) { opened++; return lazyMongo(t), nil, nil }
	base := Connection{ID: "c1", Engine: "mongodb", Host: "db", Port: 27017, Username: "app", Password: "one"}
	first, releaseFirst, err := cache.checkout(poolKey(base), open)
	if err != nil {
		t.Fatal(err)
	}
	second, releaseSecond, _ := cache.checkout(poolKey(base), open)
	if first != second || opened != 1 {
		t.Fatalf("same connection opened %d clients", opened)
	}
	edited := base
	edited.Password = "two"
	third, releaseThird, _ := cache.checkout(poolKey(edited), open)
	if third == first || opened != 2 {
		t.Fatal("a changed password reused the old client")
	}
	releaseFirst()
	releaseFirst() // a second call is a no-op
	releaseSecond()
	releaseThird()
	cache.mu.Lock()
	users := cache.entries[poolKey(base)].users
	cache.mu.Unlock()
	if users != 0 {
		t.Fatalf("users=%d after every release", users)
	}
}

func TestMongoClientsCloseWhenIdleOrInvalidatedButNotInUse(t *testing.T) {
	cache := &mongoClientCache{entries: map[string]*mongoClientEntry{}}
	open := func() (*mongo.Client, *ssh.Client, error) { return lazyMongo(t), nil, nil }
	idle := Connection{ID: "idle", Engine: "mongodb", Host: "db", Port: 27017}
	busy := Connection{ID: "busy", Engine: "mongodb", Host: "db", Port: 27017}
	_, releaseIdle, _ := cache.checkout(poolKey(idle), open)
	releaseIdle()
	busyClient, releaseBusy, _ := cache.checkout(poolKey(busy), open)
	cache.reapIdle(time.Now().Add(2 * mongoClientIdle))
	cache.mu.Lock()
	_, idleKept := cache.entries[poolKey(idle)]
	busyEntry := cache.entries[poolKey(busy)]
	cache.mu.Unlock()
	if idleKept || busyEntry == nil {
		t.Fatalf("idle kept=%v, busy entry=%v", idleKept, busyEntry)
	}
	// An edit or delete retires the client; the request using it keeps it
	// until it releases, and the next request gets a new one.
	cache.invalidate("busy")
	again, releaseAgain, _ := cache.checkout(poolKey(busy), open)
	if again == busyClient {
		t.Fatal("an invalidated client was handed out again")
	}
	if !busyEntry.retired || busyEntry.users != 1 {
		t.Fatalf("retired=%v users=%d", busyEntry.retired, busyEntry.users)
	}
	releaseBusy()
	releaseAgain()
}

func TestMongoClientsOpenOnceUnderConcurrentFirstUse(t *testing.T) {
	cache := &mongoClientCache{entries: map[string]*mongoClientEntry{}}
	key := poolKey(Connection{ID: "race", Engine: "mongodb", Host: "db", Port: 27017})
	var wait sync.WaitGroup
	clients := make([]*mongo.Client, 20)
	for index := range clients {
		wait.Add(1)
		go func() {
			defer wait.Done()
			client, release, err := cache.checkout(key, func() (*mongo.Client, *ssh.Client, error) { return lazyMongo(t), nil, nil })
			if err != nil {
				t.Error(err)
				return
			}
			clients[index] = client
			release()
		}()
	}
	wait.Wait()
	for _, client := range clients[1:] {
		if client != clients[0] {
			t.Fatal("concurrent first requests got different clients")
		}
	}
}
