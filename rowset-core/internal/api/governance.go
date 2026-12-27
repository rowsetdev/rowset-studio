package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/policy"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// statementRules are the policies that apply to one caller on one
// connection, resolved once and used for every statement of a request.
type statementRules struct {
	server     *Server
	request    *http.Request
	identity   domain.Identity
	role       AccessRole
	connection domain.Connection

	disabled, enabled map[string]bool
	rowLimit, timeout int
}

func (s *Server) statementRules(r *http.Request, identity domain.Identity, role AccessRole, connection domain.Connection) (statementRules, error) {
	rules := statementRules{server: s, request: r, identity: identity, role: role, connection: connection}
	var err error
	rules.disabled, rules.enabled, rules.rowLimit, rules.timeout, err = s.resolvePolicies(r, identity, connection)
	return rules, err
}

// callerRules is statementRules for the signed-in caller; on failure the
// error response has been written.
func (s *Server) callerRules(w http.ResponseWriter, r *http.Request, connection domain.Connection) (statementRules, bool) {
	identity := identityFromContext(r.Context())
	role, err := s.role(r.Context(), identity.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "role missing")
		return statementRules{}, false
	}
	rules, err := s.statementRules(r, identity, role, connection)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "governance rules unavailable")
		return statementRules{}, false
	}
	return rules, true
}

// builtin is the verdict of the built-in policies alone. A read-only role
// and a read-only connection each make the statement read-only.
func (g statementRules) builtin(info sqlguard.Info) policy.Decision {
	return policy.Evaluate(policy.Input{Statement: info, Role: g.role.Name, ReadOnly: g.role.ReadOnly || g.connection.ReadOnly, Environment: g.connection.Environment, Disabled: g.disabled, Enabled: g.enabled})
}

// decide is the verdict of every policy, with the row cap that applies.
// Custom policies do not bind the administrators of a shared server.
func (g statementRules) decide(info sqlguard.Info) (policy.Decision, int, error) {
	decision := g.builtin(info)
	if g.server.config.Shared && g.identity.IsAdmin() {
		return decision, g.rowLimit, nil
	}
	return g.server.applyCustomPolicies(g.request, g.identity, g.connection, info, decision, g.rowLimit)
}

// fingerprint names a statement in the activity log: its normalized text
// and its hash.
type fingerprint func(info sqlguard.Info, text string) (normalized, hash string)

func sqlFingerprint(info sqlguard.Info, _ string) (string, string) { return sqlguard.Normalize(info) }
func cqlFingerprint(_ sqlguard.Info, text string) (string, string) {
	return "", sqlguard.ExactHash(text)
}
func noFingerprint(sqlguard.Info, string) (string, string) { return "", "" }

// allow decides a statement and returns the row cap for it. When it may not
// run, the refusal is recorded under text and the response written.
func (g statementRules) allow(w http.ResponseWriter, info sqlguard.Info, text string, name fingerprint) (rowLimit int, ok bool) {
	decision, rowLimit, err := g.decide(info)
	return rowLimit, g.answer(w, info, text, name, decision, err)
}

func (g statementRules) answer(w http.ResponseWriter, info sqlguard.Info, text string, name fingerprint, decision policy.Decision, err error) bool {
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "governance rules unavailable")
		return false
	}
	if decision.Effect != policy.Allow {
		normalized, hash := name(info, text)
		g.server.recordActivity(g.request, g.connection.ID, text, "blocked", 0, 0, normalized, hash, auditMeta{decision: "deny", reason: decision.Reason, policyID: decision.PolicyID})
		writePolicyError(w, http.StatusForbidden, "POLICY_DENIED", decision)
		return false
	}
	return true
}

func (s *Server) resolvePolicies(r *http.Request, identity domain.Identity, connection domain.Connection) (map[string]bool, map[string]bool, int, int, error) {
	disabled, enabled := map[string]bool{}, map[string]bool{}
	items, err := s.store.ListPolicyOverrides(r.Context(), identity.OrgID)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	type override struct {
		key     string
		enabled bool
		config  *string
	}
	var connectionItems, roleItems []override
	apply := func(item override) (int, int) {
		if item.enabled {
			delete(disabled, item.key)
			enabled[item.key] = true
		} else {
			disabled[item.key] = true
			delete(enabled, item.key)
		}
		if item.key == "limit_rows" && !item.enabled {
			return 0, -1
		}
		if item.key == "limit_rows" && item.config != nil {
			value, _ := strconv.Atoi(strings.TrimSpace(*item.config))
			return value, -1
		}
		if item.key == "query_timeout_seconds" && !item.enabled {
			return -1, 0
		}
		if item.key == "query_timeout_seconds" && item.config != nil {
			value, _ := strconv.Atoi(strings.TrimSpace(*item.config))
			return -1, value
		}
		return -1, -1
	}
	rowLimit, queryTimeout := 0, 0
	for _, item := range items {
		key, target, scoped := strings.Cut(item.Key, "@")
		if !scoped {
			if rows, timeout := apply(override{key, item.Enabled, item.Config}); rows >= 0 {
				rowLimit = rows
			} else if timeout >= 0 {
				queryTimeout = timeout
			}
			continue
		}
		if target == connection.ID {
			connectionItems = append(connectionItems, override{key, item.Enabled, item.Config})
		}
		if strings.HasPrefix(target, "role:") && strings.EqualFold(strings.TrimPrefix(target, "role:"), identity.Role) {
			roleItems = append(roleItems, override{key, item.Enabled, item.Config})
		}
	}
	for _, item := range append(connectionItems, roleItems...) {
		if rows, timeout := apply(item); rows >= 0 {
			rowLimit = rows
		} else if timeout >= 0 {
			queryTimeout = timeout
		}
	}
	return disabled, enabled, rowLimit, queryTimeout, nil
}

func (s *Server) applyCustomPolicies(r *http.Request, identity domain.Identity, connection domain.Connection, info sqlguard.Info, decision policy.Decision, limit int) (policy.Decision, int, error) {
	items, err := s.store.ListCustomPolicies(r.Context(), identity.OrgID)
	if err != nil {
		return decision, limit, err
	}
	return evaluateCustomPolicies(items, identity, connection, info, decision, limit)
}

func evaluateCustomPolicies(items []domain.CustomPolicy, identity domain.Identity, connection domain.Connection, info sqlguard.Info, decision policy.Decision, limit int) (policy.Decision, int, error) {
	hasKind := func(kind string) bool {
		for _, actual := range append([]sqlguard.Kind{info.Kind}, info.Kinds...) {
			if strings.EqualFold(string(actual), strings.TrimSpace(kind)) {
				return true
			}
		}
		return false
	}
	for _, item := range items {
		if !item.Enabled || item.ConnectionID != nil && *item.ConnectionID != connection.ID || item.RoleName != nil && !strings.EqualFold(*item.RoleName, identity.Role) {
			continue
		}
		matchTable, matchSchema := false, false
		for _, table := range info.Tables {
			matchTable = matchTable || strings.EqualFold(table.Name, strings.TrimSpace(item.Config))
			matchSchema = matchSchema || table.Schema == "*" || strings.EqualFold(table.Schema, strings.TrimSpace(item.Config))
		}
		blocks := func(reason string) policy.Decision {
			return policy.Decision{Effect: policy.Deny, PolicyID: "custom:" + item.ID, Reason: reason, Risk: policy.High}
		}
		switch item.Kind {
		case "deny_table":
			if matchTable {
				return blocks("policy '" + item.Name + "' blocks table " + item.Config), limit, nil
			}
		case "deny_schema":
			if matchSchema {
				return blocks("policy '" + item.Name + "' blocks schema " + item.Config), limit, nil
			}
		case "deny_statement":
			if hasKind(item.Config) {
				return blocks("policy '" + item.Name + "' blocks " + item.Config + " statements"), limit, nil
			}
		case "limit_rows":
			if hasKind(string(sqlguard.Select)) {
				if value, err := strconv.Atoi(strings.TrimSpace(item.Config)); err == nil && value > 0 && (limit == 0 || value < limit) {
					limit = value
				}
			}
		case "deny_write_outside_hours":
			if hasKind(string(sqlguard.Insert)) || hasKind(string(sqlguard.Update)) || hasKind(string(sqlguard.Delete)) || hasKind(string(sqlguard.DDL)) {
				parts := strings.Split(item.Config, "-")
				if len(parts) == 2 {
					start, firstErr := time.Parse("15:04", strings.TrimSpace(parts[0]))
					end, secondErr := time.Parse("15:04", strings.TrimSpace(parts[1]))
					if firstErr == nil && secondErr == nil {
						now := time.Now()
						minute, startMinute, endMinute := now.Hour()*60+now.Minute(), start.Hour()*60+start.Minute(), end.Hour()*60+end.Minute()
						inside := minute >= startMinute && minute <= endMinute
						if startMinute > endMinute {
							inside = minute >= startMinute || minute <= endMinute
						}
						if !inside {
							return blocks("policy '" + item.Name + "' blocks writes outside " + item.Config), limit, nil
						}
					}
				}
			}
		}
	}
	return decision, limit, nil
}
