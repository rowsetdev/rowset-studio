package engine

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/dns"
)

// fakeSRV answers the driver's lookups for one cluster.
func fakeSRV(t *testing.T, cluster string, txt []string, servers ...*net.SRV) {
	t.Helper()
	original := dns.DefaultResolver
	t.Cleanup(func() { dns.DefaultResolver = original })
	dns.DefaultResolver = &dns.Resolver{
		LookupSRV: func(service, proto, name string) (string, []*net.SRV, error) {
			if service != "mongodb" || proto != "tcp" || name != cluster {
				return "", nil, errors.New("no such host")
			}
			return "", servers, nil
		},
		LookupTXT: func(string) ([]string, error) { return txt, nil },
	}
}

func TestMongoSRVLooksUpTheServers(t *testing.T) {
	fakeSRV(t, "cluster0.abcde.example.net", []string{"authSource=admin&replicaSet=atlas-1"},
		&net.SRV{Target: "shard-0.abcde.example.net.", Port: 27017}, &net.SRV{Target: "shard-1.abcde.example.net.", Port: 27018})
	connection := Connection{Engine: "mongodb", Host: "mongodb+srv://cluster0.abcde.example.net", Port: 27017, Username: "app", Password: "p@ss/word", TLS: TLSSettings{Mode: TLSVerifyFull}}
	opts, err := mongoOptions(connection)
	if err != nil {
		t.Fatal(err)
	}
	if hosts := slices.Sorted(slices.Values(opts.Hosts)); !slices.Equal(hosts, []string{"shard-0.abcde.example.net:27017", "shard-1.abcde.example.net:27018"}) {
		t.Fatalf("hosts: %v", hosts)
	}
	if opts.ReplicaSet == nil || *opts.ReplicaSet != "atlas-1" {
		t.Fatal("the TXT record's replica set is lost")
	}
	// An empty name makes the driver check each server's own name.
	if opts.TLSConfig == nil || opts.TLSConfig.ServerName != "" || opts.TLSConfig.InsecureSkipVerify {
		t.Fatalf("TLS: %#v", opts.TLSConfig)
	}
	if opts.Auth == nil || opts.Auth.Username != "app" || opts.Auth.Password != "p@ss/word" || opts.Auth.AuthSource != "admin" {
		t.Fatalf("credentials: %#v", opts.Auth)
	}

	connection.TLS = TLSSettings{Mode: TLSDisable}
	if opts, err = mongoOptions(connection); err != nil || opts.TLSConfig != nil {
		t.Fatalf("TLS is off for this connection: %#v %v", opts, err)
	}

	connection.Host = "mongodb+srv://other.abcde.example.net"
	if _, err = mongoOptions(connection); err == nil || !strings.Contains(err.Error(), "could not look up mongodb+srv://other.abcde.example.net") {
		t.Fatalf("unknown cluster: %v", err)
	}
}

func TestMongoSRVHostIsOnlyAName(t *testing.T) {
	for _, host := range []string{"user:pass@cluster0.abcde.example.net", "cluster0.example.net:27017", "cluster0.example.net/?tls=false", "cluster0", ""} {
		if ValidateMongoSRVHost(host) == nil {
			t.Errorf("%q accepted", host)
		}
	}
	if name, srv := MongoSRVHost(" MongoDB+SRV://cluster0.example.net/ "); !srv || name != "cluster0.example.net" {
		t.Errorf("read as %q %t", name, srv)
	}
	if _, srv := MongoSRVHost("localhost"); srv {
		t.Error("a plain host is no SRV address")
	}
}

func TestLiveMongoSRV(t *testing.T) {
	if os.Getenv("ROWSET_TEST_MONGODB_HOST") == "" {
		t.Skip("ROWSET_TEST_MONGODB_HOST is not set")
	}
	port := 27017
	if value := os.Getenv("ROWSET_MATRIX_MONGODB_PORT"); value != "" {
		port, _ = strconv.Atoi(value)
	}
	fakeSRV(t, "cluster.rowset.localhost", nil, &net.SRV{Target: "db.rowset.localhost.", Port: uint16(port)})
	m := NewManager()
	defer m.Close()
	if err := m.Test(context.Background(), Connection{ID: "srv", Engine: "mongodb", Host: "mongodb+srv://cluster.rowset.localhost", Port: 27017, Database: "admin", TLS: TLSSettings{Mode: TLSDisable}}); err != nil {
		t.Fatal(err)
	}
}
