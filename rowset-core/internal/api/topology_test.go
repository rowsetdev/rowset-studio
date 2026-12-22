package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/config"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

func TestEffectiveNodeRoleEnforcesRolePolicy(t *testing.T) {
	primary, secondary := "primary", "secondary"
	tests := []struct {
		name, policy, fallback, want string
		requested                    *string
	}{
		{"primary policy ignores secondary request", "primary_only", "secondary", "primary", &secondary},
		{"secondary policy ignores primary request", "secondary_only", "primary", "secondary", &primary},
		{"selectable honors request", "user_selectable", "primary", "secondary", &secondary},
		{"selectable uses default", "user_selectable", "secondary", "secondary", nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := effectiveNodeRole(test.policy, test.fallback, test.requested)
			if err != nil || got != test.want {
				t.Fatalf("got %q, %v; want %q", got, err, test.want)
			}
		})
	}
	if _, err := effectiveNodeRole("invalid", "primary", nil); err == nil {
		t.Fatal("invalid policy was accepted")
	}
	invalid := "replica"
	if _, err := effectiveNodeRole("user_selectable", "primary", &invalid); err == nil {
		t.Fatal("invalid requested role was accepted")
	}
}

func TestFreshNodeFailsClosedForStaleOrWritableSecondary(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	stale := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	server := &Server{config: config.Config{TopologyCheckIntervalSecs: 10}}
	nodes := []domain.ConnectionNode{
		{Name: "stale", DetectedRole: "primary", Health: "healthy", LastCheckedAt: &stale},
		{Name: "writable-replica", DetectedRole: "secondary", Health: "healthy", ReadOnly: false, LastCheckedAt: &now},
		{Name: "verified-replica", DetectedRole: "secondary", Health: "healthy", ReadOnly: true, LastCheckedAt: &now},
	}
	if _, ok := server.freshNode(nodes, "primary"); ok {
		t.Fatal("stale primary was routed")
	}
	got, ok := server.freshNode(nodes, "secondary")
	if !ok || got.Name != "verified-replica" {
		t.Fatalf("unexpected secondary selection: %#v, %v", got, ok)
	}
}

func TestTopologyTruthyHandlesDriverRepresentations(t *testing.T) {
	for _, value := range []any{true, int64(1), int32(1), 1, "on", "TRUE"} {
		if !topologyTruthy(value) {
			t.Fatalf("expected truthy: %#v", value)
		}
	}
	for _, value := range []any{false, int64(0), "off", nil} {
		if topologyTruthy(value) {
			t.Fatalf("expected false: %#v", value)
		}
	}
}

func TestAQueryOnANeverVerifiedConnectionSaysWhyTheDatabaseRefused(t *testing.T) {
	refusal := `failed SASL auth: FATAL: password authentication failed for user "postgres" (SQLSTATE 28P01)`
	nodes := []domain.ConnectionNode{{Name: "primary", LastError: &refusal}}
	reason := nodeReason(nodes)
	if !strings.Contains(reason, "password authentication failed") {
		t.Fatalf("the refusal is not in the message a query gets back: %q", reason)
	}
	full := noNodeMessage(nodes, "primary")
	if !strings.Contains(full, "28P01") {
		t.Fatalf("the database's own words were dropped: %q", full)
	}
	if strings.Contains(full, "node is available") {
		t.Fatalf("a one node connection should not be told about node health: %q", full)
	}
}

func TestANodeWithNothingToSayLeavesTheMessageAsItWas(t *testing.T) {
	blank := "   "
	for _, nodes := range [][]domain.ConnectionNode{
		nil,
		{{Name: "primary"}},
		{{Name: "primary", LastError: &blank}},
	} {
		if reason := nodeReason(nodes); reason != "" {
			t.Fatalf("expected no added reason, got %q", reason)
		}
		if got := noNodeMessage(nodes, "primary"); got != "no healthy verified primary node is available" {
			t.Fatalf("expected the plain message, got %q", got)
		}
	}
}

func TestSeveralNodesSayWhichOneRefused(t *testing.T) {
	refusal := "dial tcp 10.0.0.9:5432: connect: connection refused"
	nodes := []domain.ConnectionNode{{Name: "replica-2"}, {Name: "replica-3", LastError: &refusal}}
	message := noNodeMessage(nodes, "primary")
	if !strings.Contains(message, "replica-3") || !strings.Contains(message, "connection refused") {
		t.Fatalf("the failing node is not named: %q", message)
	}
	if !strings.Contains(message, "no healthy verified primary node is available") {
		t.Fatalf("with several nodes the routing still matters: %q", message)
	}
}

func TestAProbeWithNoWordsStillSaysSomething(t *testing.T) {
	if got := probeReason(errors.New("")); got != "health check failed" {
		t.Fatalf("expected a fallback, got %q", got)
	}
	long := probeReason(errors.New(strings.Repeat("x", 900)))
	if len(long) > 520 || !strings.HasSuffix(long, "...") {
		t.Fatalf("a long refusal was not cut back: %d bytes", len(long))
	}
}

// A driver that panics during a background health check marks that node
// unreachable and leaves the Core and the other nodes' checks running.
func TestTopologyHealthCheckSurvivesAPanickingProbe(t *testing.T) {
	s, identity := personalServer(t)
	ctx := context.Background()
	connection := domain.Connection{ID: "cluster", OrgID: identity.OrgID, Name: "Cluster", Engine: "postgres", Host: "db1", Port: 5432, Database: "app", CreatedAt: store.NowString()}
	if err := s.store.CreateConnection(ctx, connection); err != nil {
		t.Fatal(err)
	}
	if err := s.store.ReplaceConnectionNodes(ctx, connection.ID, []domain.ConnectionNode{
		{ID: "n1", Name: "db1", Host: "db1", Port: 5432, DetectedRole: "unknown", Health: "unknown", CreatedAt: store.NowString()},
		{ID: "n2", Name: "db2", Host: "db2", Port: 5432, DetectedRole: "unknown", Health: "unknown", CreatedAt: store.NowString()},
	}); err != nil {
		t.Fatal(err)
	}
	s.probeNode = func(_ context.Context, _ domain.Connection, node domain.ConnectionNode) (string, bool, error) {
		if node.Name == "db1" {
			panic("driver bug")
		}
		return "primary", false, nil
	}
	s.refreshConnectionTopology(ctx, connection.ID)
	nodes, err := s.store.ListConnectionNodes(ctx, connection.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("nodes=%v err=%v", nodes, err)
	}
	for _, node := range nodes {
		switch node.Name {
		case "db1":
			if node.Health != "unreachable" || node.LastError == nil || !strings.Contains(*node.LastError, "internal error") {
				t.Fatalf("panicking node: %+v", node)
			}
		case "db2":
			if node.Health != "healthy" || node.DetectedRole != "primary" {
				t.Fatalf("healthy node: %+v", node)
			}
		}
	}
}
