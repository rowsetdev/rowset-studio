package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// ElasticsearchRequest is one Kibana Dev Tools style request, "GET
// /orders/_search" with an optional JSON body, read for what it does so the
// same guardrails as the document browser apply.
type ElasticsearchRequest struct {
	Method string
	Path   string // without the leading slash and without the query string
	Query  string // the raw query string, if any
	Body   []byte
	// Kind is what the request does in policy terms; Index is its target
	// (an index, pattern or alias, "" for the cluster); DocID is set when
	// the request writes or deletes exactly one document.
	Kind     sqlguard.Kind
	Kinds    []sqlguard.Kind
	Index    string
	DocID    string
	HasWhere bool
	IsDrop   bool // deleting an index or template, gated like DROP
	// Names are the indices, aliases and patterns the request reaches, from
	// its path, its query string and its body ("*" when it reaches all).
	Names []string
	// Search is set for a search whose size the read limit caps.
	Search bool
}

// The read endpoints a POST may call: they take a body but change nothing.
var elasticsearchPostReads = map[string]bool{
	"_search": true, "_msearch": true, "_count": true, "_mget": true, "_validate": true,
	"_explain": true, "_field_caps": true, "_termvectors": true, "_mtermvectors": true,
	"_rank_eval": true, "_search_shards": true, "_analyze": true, "_sql": true,
	"_render": true, "_pit": true, "_eql": true, "_esql": true, "_query": true, "_refresh": true,
}

// Index-level changes to an index's definition, gated like ALTER.
var elasticsearchIndexAlters = map[string]bool{
	"_mapping": true, "_settings": true, "_alias": true, "_aliases": true, "_open": true,
	"_close": true, "_rollover": true, "_forcemerge": true, "_cache": true, "_flush": true,
	"_shrink": true, "_split": true, "_clone": true,
}

// ParseElasticsearchRequest reads "METHOD path" and classifies it. Cluster
// administration (_cluster settings, _snapshot, _security, _nodes, _ilm,
// _license, …) is refused for writes; Rowset is a data tool, not a console
// for the cluster's configuration.
func ParseElasticsearchRequest(method, target string, body []byte) (ElasticsearchRequest, error) {
	request, err := classifyElasticsearchRequest(method, target, body)
	if err == nil {
		request.Names = elasticsearchNames(request)
		if strings.HasSuffix(request.Path, "_bulk") && (request.Kind == sqlguard.Update || request.Kind == sqlguard.Delete) {
			request.Kinds = elasticsearchBulkKinds(body)
		}
	}
	return request, err
}

func classifyElasticsearchRequest(method, target string, body []byte) (ElasticsearchRequest, error) {
	request := ElasticsearchRequest{Method: strings.ToUpper(strings.TrimSpace(method)), Body: body}
	switch request.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return request, fmt.Errorf("method must be GET, HEAD, POST, PUT or DELETE, not %q", method)
	}
	target = strings.TrimSpace(target)
	if strings.Contains(target, "://") || strings.ContainsAny(target, " \t\r\n\x00#") {
		return request, errors.New("the path is relative to the connection, such as /orders/_search")
	}
	path, query, _ := strings.Cut(strings.TrimLeft(target, "/"), "?")
	unescaped, err := url.PathUnescape(path)
	if err != nil {
		return request, fmt.Errorf("path: %w", err)
	}
	if strings.Contains("/"+unescaped+"/", "/../") || strings.Contains("/"+unescaped+"/", "/./") {
		return request, errors.New("the path may not contain . or .. segments")
	}
	if strings.HasPrefix(unescaped, "_") != strings.HasPrefix(path, "_") {
		return request, errors.New("write the first part of the path without escapes")
	}
	request.Path, request.Query = strings.TrimRight(path, "/"), query
	segments := strings.Split(request.Path, "/")
	if request.Path == "" {
		segments = nil
	}
	read := request.Method == http.MethodGet || request.Method == http.MethodHead
	if len(segments) == 0 {
		if read {
			request.Kind = sqlguard.Select
			return request, nil
		}
		return request, errors.New("only GET / is allowed on the cluster root")
	}
	if strings.HasPrefix(segments[0], "_") {
		return classifyElasticsearchCluster(request, segments, read)
	}
	if request.Index, err = url.PathUnescape(segments[0]); err != nil {
		return request, fmt.Errorf("path: %w", err)
	}
	if len(segments) == 1 {
		switch request.Method {
		case http.MethodGet, http.MethodHead:
			request.Kind = sqlguard.Select
		case http.MethodPut:
			request.Kind = sqlguard.DDL
		case http.MethodDelete:
			request.Kind, request.IsDrop = sqlguard.DDL, true
		default:
			return request, fmt.Errorf("%s /%s is not an Elasticsearch request; use /%s/_doc to add a document", request.Method, request.Path, request.Index)
		}
		return request, nil
	}
	endpoint := segments[1]
	switch {
	case read:
		request.Kind = sqlguard.Select
		request.Search = endpoint == "_search"
		request.HasWhere = endpoint == "_doc" || endpoint == "_source"
	case endpoint == "_doc" || endpoint == "_create":
		switch {
		case request.Method == http.MethodDelete && len(segments) == 3 && endpoint == "_doc":
			request.Kind, request.DocID, request.HasWhere = sqlguard.Delete, segments[2], true
		case request.Method == http.MethodDelete:
			return request, errors.New("DELETE takes one document: /index/_doc/id")
		case len(segments) == 3:
			request.Kind, request.DocID, request.HasWhere = sqlguard.Update, segments[2], true
		case len(segments) == 2 && request.Method == http.MethodPost:
			request.Kind = sqlguard.Insert
		default:
			return request, fmt.Errorf("%s /%s: name the document, /%s/%s/id", request.Method, request.Path, request.Index, endpoint)
		}
	case endpoint == "_update" && request.Method == http.MethodPost && len(segments) == 3:
		request.Kind, request.DocID, request.HasWhere = sqlguard.Update, segments[2], true
	case endpoint == "_delete_by_query" && request.Method == http.MethodPost:
		request.Kind, request.HasWhere = sqlguard.Delete, elasticsearchRequestNarrows(query, body)
	case endpoint == "_update_by_query" && request.Method == http.MethodPost:
		request.Kind, request.HasWhere = sqlguard.Update, elasticsearchRequestNarrows(query, body)
	case endpoint == "_bulk" && request.Method != http.MethodDelete:
		request.Kind, request.HasWhere = elasticsearchBulkKind(body), true
	case elasticsearchPostReads[endpoint] && request.Method == http.MethodPost:
		request.Kind = sqlguard.Select
		request.Search = endpoint == "_search"
	case elasticsearchIndexAlters[endpoint]:
		request.Kind = sqlguard.DDL
	default:
		return request, fmt.Errorf("%s /%s is not one of the index requests Rowset runs", request.Method, request.Path)
	}
	return request, nil
}

func classifyElasticsearchCluster(request ElasticsearchRequest, segments []string, read bool) (ElasticsearchRequest, error) {
	endpoint := segments[0]
	switch {
	case read:
		request.Kind = sqlguard.Select
		request.Search = endpoint == "_search"
	case elasticsearchPostReads[endpoint] && request.Method == http.MethodPost,
		endpoint == "_search" && len(segments) > 1 && (segments[1] == "scroll" || segments[1] == "template"),
		endpoint == "_pit" && request.Method == http.MethodDelete:
		request.Kind = sqlguard.Select
		request.Search = endpoint == "_search" && len(segments) == 1
	case endpoint == "_bulk" && request.Method != http.MethodDelete:
		request.Kind, request.HasWhere = elasticsearchBulkKind(request.Body), true
	case endpoint == "_aliases" && request.Method == http.MethodPost:
		request.Kind = sqlguard.DDL
	case (endpoint == "_index_template" || endpoint == "_component_template") && len(segments) == 2:
		if request.Method == http.MethodDelete {
			request.Kind, request.IsDrop = sqlguard.DDL, true
		} else {
			request.Kind = sqlguard.DDL
		}
		request.Index = segments[1]
	default:
		return request, fmt.Errorf("%s /%s is a cluster administration request; Rowset runs reads, document and index requests", request.Method, request.Path)
	}
	return request, nil
}

// elasticsearchResponseLimit caps what a request returns into the editor.
const elasticsearchResponseLimit = 16 << 20

// LimitElasticsearchSearch caps a search body's size at limit, including
// Elasticsearch's default of 10 when no size was supplied.
func LimitElasticsearchSearch(body []byte, limit int) ([]byte, bool, error) {
	if limit <= 0 {
		return body, false, nil
	}
	object := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &object); err != nil {
			return nil, false, fmt.Errorf("the search body is not a JSON object: %w", err)
		}
	}
	size := 10
	if raw, ok := object["size"]; ok {
		if err := json.Unmarshal(raw, &size); err != nil || size < 0 {
			return nil, false, errors.New("search size must be a non-negative integer")
		}
	}
	if size <= limit {
		return body, false, nil
	}
	object["size"] = json.RawMessage(fmt.Sprint(limit))
	capped, err := json.Marshal(object)
	return capped, true, err
}

// LimitElasticsearchSearchQuery caps a size= query parameter the same way.
func LimitElasticsearchSearchQuery(query string, limit int) (string, bool, error) {
	values, err := url.ParseQuery(query)
	if err != nil || limit <= 0 {
		return query, false, err
	}
	lowered := false
	if values.Has("source") {
		if len(values["source"]) != 1 {
			return query, false, errors.New("supply one search source")
		}
		body, capped, err := LimitElasticsearchSearch([]byte(values.Get("source")), limit)
		if err != nil {
			return query, false, err
		}
		if capped {
			values.Set("source", string(body))
			lowered = true
		}
	}
	if values.Has("size") {
		for _, raw := range values["size"] {
			size, err := strconv.Atoi(raw)
			if err != nil || size < 0 {
				return query, false, errors.New("search size must be a non-negative integer")
			}
			if size > limit {
				values.Set("size", strconv.Itoa(limit))
				lowered = true
			}
		}
	}
	if !lowered {
		return query, false, nil
	}
	return values.Encode(), true, nil
}

// ElasticsearchRequest sends the request and returns the status and the
// JSON (or, for _cat without format=json, text) the cluster answered with.
func (m *Manager) ElasticsearchRequest(ctx context.Context, connection Connection, request ElasticsearchRequest) (int, string, []byte, error) {
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return 0, "", nil, err
	}
	defer cleanup()
	target := "/" + request.Path
	if request.Query != "" {
		target += "?" + request.Query
	}
	var body io.Reader
	if len(request.Body) > 0 {
		body = bytes.NewReader(request.Body)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, target, body)
	if err != nil {
		return 0, "", nil, err
	}
	if len(request.Body) > 0 {
		contentType := "application/json"
		if strings.HasSuffix(request.Path, "_bulk") || strings.HasSuffix(request.Path, "_msearch") {
			contentType = "application/x-ndjson"
		}
		httpRequest.Header.Set("Content-Type", contentType)
	}
	response, err := client.Perform(httpRequest)
	if err != nil {
		return 0, "", nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, elasticsearchResponseLimit+1))
	if err != nil {
		return 0, "", nil, err
	}
	if len(data) > elasticsearchResponseLimit {
		return response.StatusCode, "", nil, fmt.Errorf("the response is larger than %d MiB; ask for less (size, _source, filter_path)", elasticsearchResponseLimit>>20)
	}
	return response.StatusCode, response.Header.Get("Content-Type"), data, nil
}
