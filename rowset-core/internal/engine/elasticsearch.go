package engine

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"

	elasticsearch "github.com/elastic/go-elasticsearch/v8"
	"github.com/elastic/go-elasticsearch/v8/esapi"
	"golang.org/x/crypto/ssh"
)

// elasticsearchClient opens a client and returns the cleanup that closes its
// transport's idle connections and its SSH tunnel, if any. Every caller must
// defer the cleanup. Each HTTP request the client makes opens a fresh
// connection through the tunnel (not a driver-level ssh.Client leak, since
// the tunnel is only closed once the whole call finishes).
// elasticsearchClient returns the connection's shared client (see
// sharedClients), whose transport keeps HTTP connections alive between
// requests, and the release every caller must defer.
func elasticsearchClient(ctx context.Context, connection Connection) (*elasticsearch.Client, func(), error) {
	shared, release, err := elasticsearchClients.checkout(poolKey(connection), func() (*sharedElasticsearch, *ssh.Client, error) {
		return openElasticsearchClient(ctx, connection)
	})
	if err != nil {
		return nil, nil, err
	}
	return shared.client, release, nil
}

type sharedElasticsearch struct {
	client    *elasticsearch.Client
	transport *http.Transport
}

func openElasticsearchClient(ctx context.Context, connection Connection) (*sharedElasticsearch, *ssh.Client, error) {
	scheme := "http"
	var tlsCfg *tls.Config
	if connection.TLS.Mode != TLSDisable && connection.TLS.Mode != "" {
		config, err := tlsConfig(connection.TLS, connection.Host)
		if err != nil {
			return nil, nil, err
		}
		scheme = "https"
		tlsCfg = config
	}
	var tunnel *ssh.Client
	var err error
	transport := &http.Transport{TLSClientConfig: tlsCfg}
	if connection.SSH.enabled() {
		tunnel, err = dialSSH(ctx, connection.SSH, nil)
		if err != nil {
			return nil, nil, err
		}
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return tunnelDial(ctx, tunnel, network, addr)
		}
	}
	address := fmt.Sprintf("%s://%s:%d", scheme, connection.Host, connection.Port)
	cfg := elasticsearch.Config{
		Addresses: []string{address},
		Transport: transport,
	}
	if connection.Username != "" {
		cfg.Username, cfg.Password = connection.Username, connection.Password
	}
	client, err := elasticsearch.NewClient(cfg)
	if err != nil {
		if tunnel != nil {
			_ = tunnel.Close()
		}
		return nil, nil, err
	}
	return &sharedElasticsearch{client: client, transport: transport}, tunnel, nil
}

func esRequest(ctx context.Context, client *elasticsearch.Client, res *esapi.Response, err error) (map[string]any, error) {
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.IsError() {
		return nil, fmt.Errorf("elasticsearch: %s", strings.TrimSpace(string(body)))
	}
	var decoded map[string]any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &decoded); err != nil {
			return nil, err
		}
	}
	return decoded, nil
}

func elasticsearchTest(ctx context.Context, connection Connection) error {
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	res, err := client.Ping(client.Ping.WithContext(ctx))
	if err != nil {
		return plainServerHint(connection, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		return fmt.Errorf("elasticsearch ping failed: %s", res.Status())
	}
	return nil
}

// elasticsearchDatabases has no real analogue; Rowset treats the single
// cluster as one database, matching how file engines report themselves.
func elasticsearchDatabases(ctx context.Context, connection Connection) ([]string, error) {
	name := connection.Database
	if strings.TrimSpace(name) == "" {
		name = "elasticsearch"
	}
	return []string{name}, nil
}

// elasticsearchSchema reports each index as a pseudo-table with its mapped
// fields as columns, the same shape MongoDB's collections use.
func elasticsearchSchema(ctx context.Context, connection Connection) (Schema, error) {
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return result, err
	}
	defer cleanup()
	res, err := client.Indices.GetMapping(client.Indices.GetMapping.WithContext(ctx))
	decoded, err := esRequest(ctx, client, res, err)
	if err != nil {
		return result, err
	}
	dbName := connection.Database
	if strings.TrimSpace(dbName) == "" {
		dbName = "elasticsearch"
	}
	for index, raw := range decoded {
		if strings.HasPrefix(index, ".") {
			continue // system/internal indices
		}
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		mappings, _ := entry["mappings"].(map[string]any)
		properties, _ := mappings["properties"].(map[string]any)
		key := tableKey(dbName, index)
		if len(properties) == 0 {
			result.Tables[key] = []Column{}
			continue
		}
		result.Tables[key] = elasticsearchColumns(dbName, index, properties)
	}
	return result, nil
}

// elasticsearchColumns lists every searchable field of a mapping the way
// Kibana's data view does: subfields of object and nested fields as
// address.city, and multi-fields as name.keyword, each with its type.
func elasticsearchColumns(dbName, index string, properties map[string]any) []Column {
	var columns []Column
	var walk func(prefix string, properties map[string]any, depth int)
	walk = func(prefix string, properties map[string]any, depth int) {
		for field, def := range properties {
			name := prefix + field
			definition, _ := def.(map[string]any)
			fieldType, _ := definition["type"].(string)
			if fieldType == "" {
				fieldType = "object"
			}
			columns = append(columns, Column{Schema: dbName, Table: index, Name: name, DataType: fieldType})
			if depth >= 20 {
				continue
			}
			if children, ok := definition["properties"].(map[string]any); ok {
				walk(name+".", children, depth+1)
			}
			if multi, ok := definition["fields"].(map[string]any); ok {
				walk(name+".", multi, depth+1)
			}
		}
	}
	walk("", properties, 0)
	// Map order is random: without a sort the columns moved on every refresh.
	sort.Slice(columns, func(i, j int) bool { return columns[i].Name < columns[j].Name })
	return columns
}

// elasticsearchDDL shows an index as the Dev Tools request that creates it:
// PUT /index with its settings, mappings and aliases. Settings the cluster
// sets by itself (uuid, creation date, version, provided name, tier routing)
// are left out, so the request runs as written on another cluster.
func elasticsearchDDL(ctx context.Context, connection Connection, kind, name string) (string, error) {
	if kind != "table" {
		return "", fmt.Errorf("no definition available for Elasticsearch %s objects", kind)
	}
	if name == "" || strings.ContainsAny(name, "/*,?#") {
		return "", errors.New("name one index")
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return "", err
	}
	defer cleanup()
	res, err := client.Indices.Get([]string{name}, client.Indices.Get.WithContext(ctx))
	decoded, err := esRequest(ctx, client, res, err)
	if err != nil {
		return "", err
	}
	entry, ok := decoded[name].(map[string]any)
	if !ok {
		return "", errors.New("object not found")
	}
	body := map[string]any{}
	if settings, ok := entry["settings"].(map[string]any); ok {
		if index, ok := settings["index"].(map[string]any); ok {
			for _, generated := range []string{"uuid", "creation_date", "version", "provided_name", "routing"} {
				delete(index, generated)
			}
			if len(index) == 0 {
				delete(settings, "index")
			}
		}
		if len(settings) > 0 {
			body["settings"] = settings
		}
	}
	for _, part := range []string{"mappings", "aliases"} {
		if value, ok := entry[part].(map[string]any); ok && len(value) > 0 {
			body[part] = value
		}
	}
	encoded, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return "", err
	}
	return "PUT /" + name + "\n" + string(encoded), nil
}

type ElasticsearchIndexInput struct {
	Index    string          `json:"index"`
	ID       string          `json:"id"`
	Document json.RawMessage `json:"document"`
}

// ElasticsearchIndex creates or fully replaces one document at index/id.
func (m *Manager) ElasticsearchIndex(ctx context.Context, connection Connection, input ElasticsearchIndexInput) (string, error) {
	if strings.TrimSpace(input.Index) == "" || strings.TrimSpace(input.ID) == "" {
		return "", errors.New("index and id are required")
	}
	if len(input.Document) == 0 {
		return "", errors.New("document is required")
	}
	var probe any
	if err := json.Unmarshal(input.Document, &probe); err != nil {
		return "", fmt.Errorf("document must be a JSON object: %w", err)
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return "", err
	}
	defer cleanup()
	res, err := client.Index(input.Index, bytes.NewReader(input.Document), client.Index.WithContext(ctx), client.Index.WithDocumentID(input.ID))
	decoded, err := esRequest(ctx, client, res, err)
	if err != nil {
		return "", err
	}
	id, _ := decoded["_id"].(string)
	return id, nil
}

// ElasticsearchBulkDoc is one document for ElasticsearchBulkIndex. ID is
// optional, unlike ElasticsearchIndex's: a bulk index commonly lets
// Elasticsearch generate ids itself.
type ElasticsearchBulkDoc struct {
	ID       string          `json:"id"`
	Document json.RawMessage `json:"document"`
}

type ElasticsearchBulkIndexInput struct {
	Index     string                 `json:"index"`
	Documents []ElasticsearchBulkDoc `json:"documents"`
}

type ElasticsearchBulkIndexResult struct {
	IDs    []string `json:"ids"`
	Errors []string `json:"errors,omitempty"`
}

// ElasticsearchBulkIndex indexes several documents in one _bulk request (up
// to 10,000), the same "no bulk APIs" limit row backups and CSV import use.
// A per-document failure (e.g. a mapping conflict) doesn't fail the whole
// call: it's reported in Errors, the same way _bulk itself reports it.
func (m *Manager) ElasticsearchBulkIndex(ctx context.Context, connection Connection, input ElasticsearchBulkIndexInput) (ElasticsearchBulkIndexResult, error) {
	if strings.TrimSpace(input.Index) == "" {
		return ElasticsearchBulkIndexResult{}, errors.New("index is required")
	}
	if len(input.Documents) == 0 {
		return ElasticsearchBulkIndexResult{}, errors.New("at least one document is required")
	}
	if len(input.Documents) > 10000 {
		return ElasticsearchBulkIndexResult{}, errors.New("at most 10000 documents can be indexed at once")
	}
	var body bytes.Buffer
	for i, doc := range input.Documents {
		if len(doc.Document) == 0 {
			return ElasticsearchBulkIndexResult{}, fmt.Errorf("document %d: document is required", i+1)
		}
		var probe any
		if err := json.Unmarshal(doc.Document, &probe); err != nil {
			return ElasticsearchBulkIndexResult{}, fmt.Errorf("document %d must be a JSON object: %w", i+1, err)
		}
		meta := map[string]string{}
		if strings.TrimSpace(doc.ID) != "" {
			meta["_id"] = doc.ID
		}
		action, err := json.Marshal(map[string]any{"index": meta})
		if err != nil {
			return ElasticsearchBulkIndexResult{}, err
		}
		body.Write(action)
		body.WriteByte('\n')
		body.Write(doc.Document)
		body.WriteByte('\n')
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return ElasticsearchBulkIndexResult{}, err
	}
	defer cleanup()
	res, err := client.Bulk(bytes.NewReader(body.Bytes()), client.Bulk.WithContext(ctx), client.Bulk.WithIndex(input.Index))
	decoded, err := esRequest(ctx, client, res, err)
	if err != nil {
		return ElasticsearchBulkIndexResult{}, err
	}
	items, _ := decoded["items"].([]any)
	result := ElasticsearchBulkIndexResult{IDs: make([]string, 0, len(items))}
	for i, raw := range items {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		action, ok := entry["index"].(map[string]any)
		if !ok {
			continue
		}
		if id, ok := action["_id"].(string); ok {
			result.IDs = append(result.IDs, id)
		}
		if errInfo, ok := action["error"]; ok && errInfo != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("document %d: %v", i+1, errInfo))
		}
	}
	return result, nil
}

type ElasticsearchUpdateInput struct {
	Index string          `json:"index"`
	ID    string          `json:"id"`
	Doc   json.RawMessage `json:"doc"`
}

// ElasticsearchUpdate merges fields into an existing document via _update.
func (m *Manager) ElasticsearchUpdate(ctx context.Context, connection Connection, input ElasticsearchUpdateInput) error {
	if strings.TrimSpace(input.Index) == "" || strings.TrimSpace(input.ID) == "" {
		return errors.New("index and id are required")
	}
	if len(input.Doc) == 0 {
		return errors.New("doc is required")
	}
	var probe any
	if err := json.Unmarshal(input.Doc, &probe); err != nil {
		return fmt.Errorf("doc must be a JSON object: %w", err)
	}
	body, err := json.Marshal(map[string]json.RawMessage{"doc": input.Doc})
	if err != nil {
		return err
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	res, err := client.Update(input.Index, input.ID, bytes.NewReader(body), client.Update.WithContext(ctx))
	_, err = esRequest(ctx, client, res, err)
	return err
}

type ElasticsearchDeleteInput struct {
	Index string `json:"index"`
	ID    string `json:"id"`
}

// ElasticsearchDelete removes one document by index/id.
func (m *Manager) ElasticsearchDelete(ctx context.Context, connection Connection, input ElasticsearchDeleteInput) error {
	if strings.TrimSpace(input.Index) == "" || strings.TrimSpace(input.ID) == "" {
		return errors.New("index and id are required")
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	res, err := client.Delete(input.Index, input.ID, client.Delete.WithContext(ctx))
	_, err = esRequest(ctx, client, res, err)
	return err
}

// ElasticsearchGet fetches one document's current _source, for row-backup
// capture before an update or delete. exists is false on a 404, which is
// not an error: the document simply isn't there to back up.
func (m *Manager) ElasticsearchGet(ctx context.Context, connection Connection, index, id string) (source json.RawMessage, exists bool, err error) {
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	res, err := client.Get(index, id, client.Get.WithContext(ctx))
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, false, err
	}
	if res.IsError() {
		return nil, false, fmt.Errorf("elasticsearch: %s", strings.TrimSpace(string(body)))
	}
	var decoded struct {
		Source json.RawMessage `json:"_source"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, false, err
	}
	return decoded.Source, true, nil
}

type ElasticsearchSearchInput struct {
	Index string          `json:"index"`
	Query json.RawMessage `json:"query"`
	// Sort orders hits and, together with SearchAfter, pages past size/10000
	// without deep pagination's from+size cost or its 10000-result limit.
	Sort json.RawMessage `json:"sort"`
	// SearchAfter continues from the last page's sort values (its response's
	// SearchAfter field); it requires Sort to be set the same way each page.
	SearchAfter json.RawMessage `json:"searchAfter"`
	// Aggs runs alongside the query; its result comes back verbatim.
	Aggs json.RawMessage `json:"aggs"`
	Size int             `json:"size"`
}

type ElasticsearchSearchResult struct {
	Documents    []json.RawMessage `json:"documents"`
	Truncated    bool              `json:"truncated"`
	Aggregations json.RawMessage   `json:"aggregations,omitempty"`
	// SearchAfter is the last hit's sort values; pass it back as the next
	// page's SearchAfter to continue, when Sort was set on this call.
	SearchAfter json.RawMessage `json:"searchAfter,omitempty"`
}

// ElasticsearchSearch runs a single search request body against one index.
// Only _search, _doc and _update are exposed (never _delete_by_query or
// other bulk/scripted write APIs); each call's guardrail statement gates
// whether it runs.
func (m *Manager) ElasticsearchSearch(ctx context.Context, connection Connection, input ElasticsearchSearchInput) (ElasticsearchSearchResult, error) {
	if strings.TrimSpace(input.Index) == "" {
		return ElasticsearchSearchResult{}, errors.New("index is required")
	}
	if input.Size <= 0 {
		input.Size = 100
	}
	if input.Size > 10000 {
		return ElasticsearchSearchResult{}, errors.New("size must be 10000 or less")
	}
	if len(input.SearchAfter) > 0 && len(input.Sort) == 0 {
		return ElasticsearchSearchResult{}, errors.New("searchAfter requires sort")
	}
	body := map[string]any{"size": input.Size}
	for _, field := range []struct {
		name  string
		value json.RawMessage
	}{{"query", input.Query}, {"sort", input.Sort}, {"search_after", input.SearchAfter}, {"aggs", input.Aggs}} {
		if len(field.value) == 0 {
			continue
		}
		var decoded any
		if err := json.Unmarshal(field.value, &decoded); err != nil {
			return ElasticsearchSearchResult{}, fmt.Errorf("%s must be valid JSON: %w", field.name, err)
		}
		body[field.name] = decoded
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return ElasticsearchSearchResult{}, err
	}
	client, cleanup, err := elasticsearchClient(ctx, connection)
	if err != nil {
		return ElasticsearchSearchResult{}, err
	}
	defer cleanup()
	res, err := client.Search(
		client.Search.WithContext(ctx),
		client.Search.WithIndex(input.Index),
		client.Search.WithBody(bytes.NewReader(encoded)),
	)
	decoded, err := esRequest(ctx, client, res, err)
	if err != nil {
		return ElasticsearchSearchResult{}, err
	}
	hitsWrap, _ := decoded["hits"].(map[string]any)
	hits, _ := hitsWrap["hits"].([]any)
	docs := make([]json.RawMessage, 0, len(hits))
	var lastSort json.RawMessage
	for _, hit := range hits {
		raw, err := json.Marshal(hit)
		if err != nil {
			continue
		}
		docs = append(docs, raw)
		if hitMap, ok := hit.(map[string]any); ok {
			if sort, ok := hitMap["sort"]; ok {
				if sortRaw, err := json.Marshal(sort); err == nil {
					lastSort = sortRaw
				}
			}
		}
	}
	result := ElasticsearchSearchResult{Documents: docs, Truncated: len(docs) == input.Size, SearchAfter: lastSort}
	if aggs, ok := decoded["aggregations"]; ok {
		if raw, err := json.Marshal(aggs); err == nil {
			result.Aggregations = raw
		}
	}
	return result, nil
}
