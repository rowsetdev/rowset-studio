package engine

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// elasticsearchRequestNarrows reports whether a _delete_by_query or
// _update_by_query selects less than every document. A q= parameter
// replaces the body's query in Elasticsearch, so it decides when present.
func elasticsearchRequestNarrows(query string, body []byte) bool {
	values, err := url.ParseQuery(query)
	if err != nil {
		return false
	}
	if values.Has("q") {
		for _, q := range values["q"] {
			if elasticsearchTextMatchesAll(q) {
				return false
			}
		}
		return true
	}
	var parsed struct {
		Query json.RawMessage `json:"query"`
	}
	return json.Unmarshal(body, &parsed) == nil && !elasticsearchMatchesAll(parsed.Query)
}

// elasticsearchMatchesAll reports whether a query selects every document:
// no query, {}, match_all, and the clauses that only wrap those.
func elasticsearchMatchesAll(raw json.RawMessage) bool {
	var query map[string]json.RawMessage
	if json.Unmarshal(raw, &query) != nil || len(query) == 0 {
		return true
	}
	for name, body := range query {
		if !elasticsearchClauseMatchesAll(name, body) {
			return false
		}
	}
	return true
}

func elasticsearchClauseMatchesAll(name string, raw json.RawMessage) bool {
	var body map[string]json.RawMessage
	_ = json.Unmarshal(raw, &body)
	switch name {
	case "match_all", "wrapper":
		// wrapper hides its query in base64; it is not read, so not trusted.
		return true
	case "bool":
		return elasticsearchBoolMatchesAll(body)
	case "constant_score":
		return elasticsearchMatchesAll(body["filter"])
	case "function_score", "script_score":
		return elasticsearchMatchesAll(body["query"])
	case "boosting":
		return elasticsearchMatchesAll(body["positive"])
	case "dis_max":
		return elasticsearchAnyMatchesAll(body["queries"])
	case "query_string", "simple_query_string":
		return elasticsearchTextMatchesAll(elasticsearchText(body["query"]))
	case "exists":
		return strings.HasPrefix(elasticsearchText(body["field"]), "_")
	case "wildcard", "regexp", "prefix":
		for _, value := range body {
			var options map[string]json.RawMessage
			if json.Unmarshal(value, &options) == nil {
				value = options["value"]
				if value == nil {
					value = options["wildcard"]
				}
			}
			if strings.Trim(elasticsearchText(value), "*.") != "" {
				return false
			}
		}
		return true
	case "script":
		script := body["script"]
		var options map[string]json.RawMessage
		if json.Unmarshal(script, &options) == nil {
			script = options["source"]
		}
		source := strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(elasticsearchText(script)), "return")), "; ")
		return source == "true"
	}
	return false
}

func elasticsearchBoolMatchesAll(body map[string]json.RawMessage) bool {
	required := 0
	for _, name := range []string{"must", "filter"} {
		for _, clause := range elasticsearchClauses(body[name]) {
			required++
			if !elasticsearchMatchesAll(clause) {
				return false
			}
		}
	}
	for _, clause := range elasticsearchClauses(body["must_not"]) {
		if !elasticsearchMatchesNone(clause) {
			return false
		}
	}
	should := elasticsearchClauses(body["should"])
	minimum := strings.Trim(string(body["minimum_should_match"]), `" `)
	if len(should) == 0 || minimum == "0" || minimum == "0%" || minimum == "" && required > 0 {
		return true
	}
	return elasticsearchAnyMatchesAll(body["should"])
}

func elasticsearchMatchesNone(raw json.RawMessage) bool {
	var query map[string]json.RawMessage
	_ = json.Unmarshal(raw, &query)
	_, none := query["match_none"]
	var ids struct {
		Values []json.RawMessage `json:"values"`
	}
	if body, ok := query["ids"]; ok && json.Unmarshal(body, &ids) == nil && len(ids.Values) == 0 {
		return true
	}
	return none
}

func elasticsearchAnyMatchesAll(raw json.RawMessage) bool {
	for _, clause := range elasticsearchClauses(raw) {
		if elasticsearchMatchesAll(clause) {
			return true
		}
	}
	return false
}

// elasticsearchClauses reads a clause list, which may also be one object.
func elasticsearchClauses(raw json.RawMessage) []json.RawMessage {
	if raw == nil {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	return []json.RawMessage{raw}
}

func elasticsearchText(raw json.RawMessage) string {
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

// elasticsearchTextMatchesAll reads a Lucene query string: *, *:* and
// _exists_:_id select every document.
func elasticsearchTextMatchesAll(text string) bool {
	text = strings.Trim(strings.TrimSpace(text), "() ")
	return text == "" || text == "*" || text == "*:*" || strings.HasPrefix(text, "_exists_:_") || text == "_id:*"
}

// elasticsearchBulkKind is what a _bulk body does in policy terms: a delete
// when any of its actions deletes.
func elasticsearchBulkKind(body []byte) sqlguard.Kind {
	if slices.Contains(elasticsearchBulkKinds(body), sqlguard.Delete) {
		return sqlguard.Delete
	}
	return sqlguard.Update
}

func elasticsearchBulkKinds(body []byte) []sqlguard.Kind {
	var kinds []sqlguard.Kind
	source := false
	for _, line := range bytes.Split(body, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if source {
			source = false
			continue
		}
		var action map[string]json.RawMessage
		if json.Unmarshal(line, &action) != nil {
			continue
		}
		for verb := range action {
			kind := sqlguard.Update
			switch verb {
			case "delete":
				kind = sqlguard.Delete
			case "create":
				kind = sqlguard.Insert
			}
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
			if verb != "delete" {
				source = true
			}
		}
	}
	return kinds
}

var elasticsearchQueryName = regexp.MustCompile(`[^\s"'` + "`" + `,()|=<>\[\]{}\\;]+`)

// elasticsearchNames collects every index name or pattern a request
// reaches. _bulk, _msearch, _mget, _aliases and terms lookups name indices
// in the body, whatever index the path has.
func elasticsearchNames(request ElasticsearchRequest) []string {
	names := []string{}
	add := func(list string) { names = addElasticsearchNames(names, list) }
	add(request.Index)
	segments := strings.Split(request.Path, "/")
	endpoint := segments[0]
	if endpoint == "_all" {
		add("*")
		if len(segments) > 1 {
			endpoint = segments[1]
		}
	}
	if request.Index != "" && len(segments) > 1 {
		endpoint = segments[1]
		if len(segments) > 2 && (endpoint == "_clone" || endpoint == "_split" || endpoint == "_shrink") {
			target, _ := url.PathUnescape(segments[2])
			add(target)
		}
	}
	if values, err := url.ParseQuery(request.Query); err == nil {
		for _, list := range values["index"] {
			add(list)
		}
		for _, source := range values["source"] {
			request.Body = append(append(bytes.Clone(request.Body), '\n'), source...)
		}
	}
	switch endpoint {
	case "_doc", "_create", "_update", "_source":
		// The body is a document, not a request.
		return names
	case "_sql", "_esql", "_query":
		// The query's own words: a policy that names one of them applies.
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(bytes.NewReader(request.Body)).Decode(&body)
		upper := strings.ToUpper(body.Query)
		for _, match := range elasticsearchQueryName.FindAllStringIndex(body.Query, -1) {
			word := body.Query[match[0]:match[1]]
			before := strings.TrimRight(upper[:match[0]], "\"'` \t\r\n")
			if strings.Trim(word, "*") == "" && !strings.HasSuffix(before, "FROM") && !strings.HasSuffix(before, ",") {
				continue
			}
			add(word)
		}
		return names
	}
	if elasticsearchBodyNames[endpoint] {
		for index, value := range elasticsearchBodyValues(request.Body) {
			elasticsearchCollectNames(value, add)
			// An _msearch header without an index searches every index.
			if header, ok := value.(map[string]any); ok && endpoint == "_msearch" && request.Index == "" && index%2 == 0 && header["index"] == nil {
				add("*")
			}
		}
	}
	if request.Index == "" && (request.Search || endpoint == "_count" || endpoint == "_eql") {
		add("*")
	}
	return names
}

// ElasticsearchNames is elasticsearchNames for the document browser: an
// index, list or pattern, and the query and aggregations sent with it.
func ElasticsearchNames(index string, bodies ...json.RawMessage) []string {
	names := addElasticsearchNames(nil, index)
	for _, body := range bodies {
		for _, value := range elasticsearchBodyValues(body) {
			elasticsearchCollectNames(value, func(list string) { names = addElasticsearchNames(names, list) })
		}
	}
	return names
}

var elasticsearchDateMath = regexp.MustCompile(`\{.*\}`)

// addElasticsearchNames adds a comma-separated list to names, once each.
func addElasticsearchNames(names []string, list string) []string {
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		if name == "_all" {
			name = "*"
		}
		if strings.HasPrefix(name, "<") {
			// Date math, <logs-{now/d}>: any date.
			name = elasticsearchDateMath.ReplaceAllString(strings.Trim(name, "<>"), "*")
		}
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// elasticsearchBodyNames are the endpoints whose body can name an index.
var elasticsearchBodyNames = map[string]bool{
	"_bulk": true, "_msearch": true, "_mget": true, "_mtermvectors": true, "_aliases": true,
	"_search": true, "_count": true, "_validate": true, "_explain": true, "_rank_eval": true,
	"_delete_by_query": true, "_update_by_query": true,
}

// elasticsearchBodyValues reads one JSON value or NDJSON lines.
func elasticsearchBodyValues(body []byte) []any {
	values := []any{}
	decoder := json.NewDecoder(bytes.NewReader(body))
	for {
		var value any
		if decoder.Decode(&value) != nil {
			return values
		}
		values = append(values, value)
	}
}

func elasticsearchCollectNames(value any, add func(string)) {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			elasticsearchCollectNames(item, add)
		}
	case map[string]any:
		for key, item := range value {
			if key == "index" || key == "_index" || key == "indices" {
				switch named := item.(type) {
				case string:
					add(named)
				case []any:
					for _, one := range named {
						if text, ok := one.(string); ok {
							add(text)
						}
					}
				}
			}
			elasticsearchCollectNames(item, add)
		}
	}
}
