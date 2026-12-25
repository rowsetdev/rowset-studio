package api

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/policy"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// nosqlStatement builds the sqlguard.Info a MongoDB/Redis/Elasticsearch
// operation is classified by, directly as Go values rather than assembling
// SQL text and reparsing it. That round trip (build a fake "UPDATE ... WHERE
// ..." string, then parse it back) is exactly what let a hardcoded WHERE
// placeholder silently defeat the without-WHERE guardrail: a struct literal
// can't "forget" to interpolate a clause the way string concatenation can.
// object is the collection/key/index name, addressed as one table so
// per-table custom policies (deny_table, deny_schema) still match it.
func nosqlStatement(kind sqlguard.Kind, database, object string, hasWhere bool) sqlguard.Info {
	return sqlguard.Info{Kind: kind, Tables: []sqlguard.TableRef{{Schema: database, Name: object}}, HasWhere: hasWhere}
}

// nosqlObjects is nosqlStatement for an operation on several keys or
// indices, each addressed as its own table.
func nosqlObjects(kind sqlguard.Kind, database string, objects []string, hasWhere bool) sqlguard.Info {
	info := sqlguard.Info{Kind: kind, HasWhere: hasWhere}
	for _, object := range objects {
		info.Tables = append(info.Tables, sqlguard.TableRef{Schema: database, Name: object})
	}
	return info
}

// policyObjects names, next to a pattern such as orders-*, the objects of
// custom policies the pattern reaches, so a policy on orders-2026 also
// applies to a request on orders-* or *.
func (s *Server) policyObjects(r *http.Request, identity domain.Identity, info sqlguard.Info) (sqlguard.Info, error) {
	var items []domain.CustomPolicy
	for _, table := range slices.Clone(info.Tables) {
		if !strings.Contains(table.Name, "*") {
			continue
		}
		if items == nil {
			var err error
			if items, err = s.store.ListCustomPolicies(r.Context(), identity.OrgID); err != nil {
				return info, err
			}
		}
		pattern, err := regexp.Compile("(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(table.Name), `\*`, ".*") + "$")
		if err != nil {
			return info, err
		}
		for _, item := range items {
			if name := strings.TrimSpace(item.Config); name != "" && pattern.MatchString(name) {
				info.Tables = append(info.Tables, sqlguard.TableRef{Schema: table.Schema, Name: name})
			}
		}
	}
	return info, nil
}

// nosqlPolicyAllowed evaluates a synthetic INSERT/UPDATE/DELETE
// classification against the same governance rules real SQL writes go
// through (read-only role/connection, disabled/enabled policy names, custom
// policies). info is never turned back into SQL or executed; it only
// classifies the operation for the policy engine, the way the read-side
// document/key guardrails already do. It writes the HTTP response itself
// and returns ok=false when the write must not proceed; on true it also
// returns the resolved policy timeout, for callers that still need to open
// a connection themselves.
func (s *Server) nosqlPolicyAllowed(w http.ResponseWriter, r *http.Request, connection domain.Connection, info sqlguard.Info, rawBody string) (timeout int, ok bool) {
	identity := identityFromContext(r.Context())
	role, err := s.role(r.Context(), identity.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "role missing")
		return 0, false
	}
	disabled, enabled, _, timeout, err := s.resolvePolicies(r, identity, connection)
	if err != nil {
		writeError(w, 500, "INTERNAL", "policies unavailable")
		return 0, false
	}
	decision := policy.Evaluate(policy.Input{Statement: info, Role: role.Name, ReadOnly: role.ReadOnly || connection.ReadOnly, Environment: connection.Environment, Disabled: disabled, Enabled: enabled})
	if slices.Contains(elasticsearchEngines.engines, connection.Engine) || info.Kind == sqlguard.Delete {
		if info, err = s.policyObjects(r, identity, info); err != nil {
			writeError(w, 500, "INTERNAL", "policies unavailable")
			return 0, false
		}
	}
	decision, _, err = s.applyCustomPolicies(r, identity, connection, info, false, decision, 0)
	if err != nil {
		writeError(w, 500, "INTERNAL", "policies unavailable")
		return 0, false
	}
	if decision.Effect != policy.Allow {
		s.recordActivity(r, connection.ID, rawBody, "blocked", 0, 0, "", "", auditMeta{decision: "deny", reason: decision.Reason, policyID: decision.PolicyID})
		writePolicyError(w, 403, "POLICY_DENIED", decision, nil)
		return 0, false
	}
	return timeout, true
}

// nosqlReadGuard is nosqlPolicyAllowed's read-side counterpart: a MongoDB
// find or aggregate, a Redis scan, an Elasticsearch search. It evaluates the
// caller's own role, like every other path does - a hardcoded "admin" here
// left role-scoped rules unevaluated for every document read - and returns
// the row cap and timeout the policies resolved to.
func (s *Server) nosqlReadGuard(w http.ResponseWriter, r *http.Request, connection domain.Connection, info sqlguard.Info, rawBody string) (limit, timeout int, ok bool) {
	identity := identityFromContext(r.Context())
	role, err := s.role(r.Context(), identity.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "role missing")
		return 0, 0, false
	}
	disabled, enabled, limit, timeout, err := s.resolvePolicies(r, identity, connection)
	if err != nil {
		writeError(w, 500, "INTERNAL", "policies unavailable")
		return 0, 0, false
	}
	decision := policy.Evaluate(policy.Input{Statement: info, Role: role.Name, ReadOnly: role.ReadOnly || connection.ReadOnly, Environment: connection.Environment, Disabled: disabled, Enabled: enabled})
	if slices.Contains(elasticsearchEngines.engines, connection.Engine) {
		if info, err = s.policyObjects(r, identity, info); err != nil {
			writeError(w, 500, "INTERNAL", "policies unavailable")
			return 0, 0, false
		}
	}
	decision, limit, err = s.applyCustomPolicies(r, identity, connection, info, false, decision, limit)
	if err != nil {
		writeError(w, 500, "INTERNAL", "policies unavailable")
		return 0, 0, false
	}
	if decision.Effect != policy.Allow {
		s.recordActivity(r, connection.ID, rawBody, "blocked", 0, 0, "", "", auditMeta{decision: "deny", reason: decision.Reason, policyID: decision.PolicyID})
		writePolicyError(w, 403, "POLICY_DENIED", decision, nil)
		return 0, 0, false
	}
	return limit, timeout, true
}

// nosqlWriteGuard is nosqlPolicyAllowed plus opening the connection, for a
// standalone (non-transaction) write.
func (s *Server) nosqlWriteGuard(w http.ResponseWriter, r *http.Request, connection domain.Connection, database string, info sqlguard.Info, rawBody string) (target engine.Connection, ctx context.Context, cancel context.CancelFunc, ok bool) {
	timeout, allowed := s.nosqlPolicyAllowed(w, r, connection, info, rawBody)
	if !allowed {
		return engine.Connection{}, nil, nil, false
	}
	target, err := s.engineConnection(r, connection, database)
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return engine.Connection{}, nil, nil, false
	}
	ctx, cancel = withConnectionTimeout(r, connection, timeout, 10*time.Minute)
	return target, ctx, cancel, true
}

// nosqlRead is nosqlReadGuard plus opening the connection. It lowers *limit
// to the policies' row cap, so the read never returns more than they allow.
func (s *Server) nosqlRead(w http.ResponseWriter, r *http.Request, connection domain.Connection, database string, info sqlguard.Info, rawBody string, limit *int, longest time.Duration) (target engine.Connection, ctx context.Context, cancel context.CancelFunc, ok bool) {
	allowedRows, timeout, allowed := s.nosqlReadGuard(w, r, connection, info, rawBody)
	if !allowed {
		return engine.Connection{}, nil, nil, false
	}
	if allowedRows > 0 && allowedRows < *limit {
		*limit = allowedRows
	}
	target, err := s.engineConnection(r, connection, database)
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return engine.Connection{}, nil, nil, false
	}
	ctx, cancel = withConnectionTimeout(r, connection, timeout, longest)
	return target, ctx, cancel, true
}

// recordOutcome records how an allowed document-engine operation ended and
// returns how long it took. A failed one is recorded with no rows and
// answered here; ok is then false.
func (s *Server) recordOutcome(w http.ResponseWriter, r *http.Request, connection domain.Connection, statement string, started time.Time, rows int64, err error) (durationMs int64, ok bool) {
	durationMs = time.Since(started).Milliseconds()
	if err != nil {
		s.recordActivity(r, connection.ID, statement, "error", 0, durationMs, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return durationMs, false
	}
	s.recordActivity(r, connection.ID, statement, "success", rows, durationMs, "", "", auditMeta{decision: "allow"})
	return durationMs, true
}
