package app

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Parse the data and method calls understood by Core. No JavaScript is executed.
type mongoShellParser struct {
	text string
	at   int
}

func (p *mongoShellParser) space() {
	for p.at < len(p.text) && unicode.IsSpace(rune(p.text[p.at])) {
		p.at++
	}
}
func (p *mongoShellParser) take(s string) bool {
	p.space()
	if strings.HasPrefix(p.text[p.at:], s) {
		p.at += len(s)
		return true
	}
	return false
}
func (p *mongoShellParser) word() string {
	p.space()
	start := p.at
	for p.at < len(p.text) {
		c := p.text[p.at]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$') {
			break
		}
		p.at++
	}
	return p.text[start:p.at]
}
func (p *mongoShellParser) quoted() (string, error) {
	p.space()
	if p.at >= len(p.text) || (p.text[p.at] != '"' && p.text[p.at] != '\'') {
		return "", fmt.Errorf("expected a quoted string")
	}
	quote := p.text[p.at]
	p.at++
	var out strings.Builder
	for p.at < len(p.text) {
		c := p.text[p.at]
		p.at++
		if c == quote {
			return out.String(), nil
		}
		if c == '\\' {
			if p.at >= len(p.text) {
				break
			}
			c = p.text[p.at]
			p.at++
			switch c {
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			case '\\', '\'', '"', '/':
				out.WriteByte(c)
			case 'u':
				if p.at+4 > len(p.text) {
					return "", fmt.Errorf("incomplete Unicode escape")
				}
				escape := `"\u` + p.text[p.at:p.at+4] + `"`
				// Decode paired UTF-16 surrogates together.
				p.at += 4
				if p.at+6 <= len(p.text) && strings.HasPrefix(p.text[p.at:], `\u`) {
					escape = escape[:len(escape)-1] + p.text[p.at:p.at+6] + `"`
					p.at += 6
				}
				var value string
				if err := json.Unmarshal([]byte(escape), &value); err != nil {
					return "", err
				}
				out.WriteString(value)
			default:
				return "", fmt.Errorf("unsupported escape \\%c", c)
			}
		} else {
			out.WriteByte(c)
		}
	}
	return "", fmt.Errorf("unterminated string")
}
func (p *mongoShellParser) value(depth int) (json.RawMessage, error) {
	if depth > 100 {
		return nil, fmt.Errorf("document nesting exceeds 100 levels")
	}
	p.space()
	if p.at >= len(p.text) {
		return nil, fmt.Errorf("expected a value")
	}
	c := p.text[p.at]
	if c == '"' || c == '\'' {
		value, err := p.quoted()
		raw, _ := json.Marshal(value)
		return raw, err
	}
	if c == '{' || c == '[' {
		p.at++
		close := "]"
		if c == '{' {
			close = "}"
		}
		var parts []string
		for !p.take(close) {
			var key string
			if c == '{' {
				p.space()
				var err error
				if p.at < len(p.text) && (p.text[p.at] == '"' || p.text[p.at] == '\'') {
					key, err = p.quoted()
				} else {
					key = p.word()
				}
				if err != nil {
					return nil, err
				}
				if key == "" || !p.take(":") {
					return nil, fmt.Errorf("expected document field and colon")
				}
			}
			raw, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			part := string(raw)
			if c == '{' {
				encoded, _ := json.Marshal(key)
				part = string(encoded) + ":" + part
			}
			parts = append(parts, part)
			if p.take(close) {
				break
			}
			if !p.take(",") {
				return nil, fmt.Errorf("expected comma or %s", close)
			}
		}
		return json.RawMessage(string(c) + strings.Join(parts, ",") + close), nil
	}
	if c == '-' || c >= '0' && c <= '9' {
		start := p.at
		for p.at < len(p.text) && strings.ContainsRune("0123456789.eE+-", rune(p.text[p.at])) {
			p.at++
		}
		raw := json.RawMessage(p.text[start:p.at])
		if !json.Valid(raw) {
			return nil, fmt.Errorf("invalid number")
		}
		return raw, nil
	}
	name := p.word()
	switch name {
	case "true", "false", "null":
		return json.RawMessage(name), nil
	case "new":
		name = p.word()
	}
	switch name {
	case "ObjectId", "ISODate", "Date", "NumberLong", "Long", "NumberInt", "Int32", "NumberDecimal", "Decimal128":
		if !p.take("(") {
			return nil, fmt.Errorf("expected ( after %s", name)
		}
		raw, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, fmt.Errorf("expected ) after %s", name)
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			value = string(raw)
		}
		tag := "$numberLong"
		switch name {
		case "ObjectId":
			if len(value) != 24 {
				return nil, fmt.Errorf("ObjectId needs 24 hexadecimal characters")
			}
			if _, err := strconv.ParseUint(value[:12], 16, 64); err != nil {
				return nil, err
			}
			if _, err := strconv.ParseUint(value[12:], 16, 64); err != nil {
				return nil, err
			}
			tag = "$oid"
		case "ISODate", "Date":
			if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
				return nil, fmt.Errorf("date needs an ISO timestamp: %w", err)
			}
			tag = "$date"
		case "NumberInt", "Int32":
			tag = "$numberInt"
		case "NumberDecimal", "Decimal128":
			tag = "$numberDecimal"
		}
		encoded, _ := json.Marshal(map[string]string{tag: value})
		return encoded, nil
	}
	return nil, fmt.Errorf("unsupported MongoDB value %q", name)
}
func (p *mongoShellParser) args() ([]json.RawMessage, error) {
	if !p.take("(") {
		return nil, fmt.Errorf("expected (")
	}
	var args []json.RawMessage
	for !p.take(")") {
		value, err := p.value(0)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
		if p.take(")") {
			break
		}
		if !p.take(",") {
			return nil, fmt.Errorf("expected comma or )")
		}
	}
	return args, nil
}

func parseMongoShell(source string) (string, map[string]json.RawMessage, error) {
	p := mongoShellParser{text: strings.TrimSpace(source)}
	fail := func(err error) (string, map[string]json.RawMessage, error) { return "", nil, err }
	if p.word() != "db" || !p.take(".") {
		return fail(fmt.Errorf("use db.collection.find(...) or db.getCollection('name').find(...)"))
	}
	collection := p.word()
	if collection == "createCollection" {
		args, err := p.args()
		if err != nil {
			return fail(err)
		}
		if len(args) != 1 || json.Unmarshal(args[0], &collection) != nil || collection == "" {
			return fail(fmt.Errorf("createCollection needs one collection name"))
		}
		input := map[string]json.RawMessage{"operation": json.RawMessage(`"createCollection"`)}
		input["collection"], _ = json.Marshal(collection)
		return "/documents/ddl", input, nil
	}
	if collection == "getCollection" {
		args, err := p.args()
		if err != nil {
			return fail(err)
		}
		if len(args) != 1 || json.Unmarshal(args[0], &collection) != nil {
			return fail(fmt.Errorf("getCollection needs one collection name"))
		}
	}
	if collection == "" || !p.take(".") {
		return fail(fmt.Errorf("choose a collection and method"))
	}
	method := p.word()
	args, err := p.args()
	if err != nil {
		return fail(err)
	}
	input := map[string]json.RawMessage{}
	input["collection"], _ = json.Marshal(collection)
	path := ""
	switch method {
	case "getIndexes":
		if len(args) != 0 {
			return fail(fmt.Errorf("getIndexes takes no arguments"))
		}
		path = "/documents/indexes"
	case "find", "findOne":
		if len(args) > 2 {
			return fail(fmt.Errorf("%s accepts filter and optional projection", method))
		}
		path = "/documents/find"
		input["filter"] = json.RawMessage("{}")
		if len(args) > 0 {
			input["filter"] = args[0]
		}
		if len(args) > 1 {
			input["project"] = args[1]
		}
		if method == "findOne" {
			input["limit"] = json.RawMessage("1")
		}
	case "aggregate":
		if len(args) != 1 {
			return fail(fmt.Errorf("aggregate needs one pipeline array"))
		}
		path = "/documents/aggregate"
		input["pipeline"] = args[0]
	case "insertOne", "insertMany", "deleteOne":
		if len(args) != 1 {
			return fail(fmt.Errorf("%s needs one argument", method))
		}
		field := "document"
		path = "/documents/insert"
		if method == "insertMany" {
			field = "documents"
			path = "/documents/insertMany"
		}
		if method == "deleteOne" {
			field = "filter"
			path = "/documents/delete"
		}
		input[field] = args[0]
	case "deleteMany":
		if len(args) != 1 {
			return fail(fmt.Errorf("deleteMany needs one filter"))
		}
		path = "/documents/delete"
		input["filter"], input["many"] = args[0], json.RawMessage("true")
	case "updateOne", "updateMany":
		if len(args) != 2 {
			return fail(fmt.Errorf("%s needs a filter and update document", method))
		}
		path = "/documents/update"
		input["filter"], input["update"] = args[0], args[1]
		if method == "updateMany" {
			input["many"] = json.RawMessage("true")
		}
	case "createIndex":
		if len(args) < 1 || len(args) > 2 {
			return fail(fmt.Errorf("createIndex needs the keys and optional options"))
		}
		path = "/documents/ddl"
		input["operation"], input["keys"] = json.RawMessage(`"createIndex"`), args[0]
		if len(args) == 2 {
			input["options"] = args[1]
		}
	case "dropIndex":
		var name string
		if len(args) != 1 || json.Unmarshal(args[0], &name) != nil {
			return fail(fmt.Errorf("dropIndex needs the index name, as getIndexes lists it"))
		}
		path = "/documents/ddl"
		input["operation"], input["name"] = json.RawMessage(`"dropIndex"`), args[0]
	case "drop":
		if len(args) != 0 {
			return fail(fmt.Errorf("drop takes no arguments"))
		}
		path = "/documents/ddl"
		input["operation"] = json.RawMessage(`"drop"`)
	case "countDocuments", "estimatedDocumentCount":
		// A $count stage returns no document when nothing matches;
		// queryDocuments shows that as 0, the way mongosh does.
		filter := json.RawMessage("{}")
		if method == "countDocuments" && len(args) == 1 {
			filter = args[0]
		} else if len(args) != 0 {
			return fail(fmt.Errorf("%s accepts only a filter", method))
		}
		path = "/documents/aggregate"
		input["pipeline"] = json.RawMessage(`[{"$match":` + string(filter) + `},{"$count":"count"}]`)
	case "distinct":
		var field string
		if len(args) < 1 || len(args) > 2 || json.Unmarshal(args[0], &field) != nil || field == "" || strings.HasPrefix(field, "$") {
			return fail(fmt.Errorf("distinct needs a field name and an optional filter"))
		}
		filter := json.RawMessage("{}")
		if len(args) == 2 {
			filter = args[1]
		}
		fieldPath, _ := json.Marshal("$" + field)
		path = "/documents/aggregate"
		input["pipeline"] = json.RawMessage(`[{"$match":` + string(filter) + `},{"$group":{"_id":null,"values":{"$addToSet":` + string(fieldPath) + `}}},{"$project":{"_id":0,"values":1}}]`)
	default:
		return fail(fmt.Errorf("unsupported collection method %q; available: find, findOne, aggregate, countDocuments, estimatedDocumentCount, distinct, getIndexes, createIndex, dropIndex, drop, insertOne, insertMany, updateOne, updateMany, deleteOne, deleteMany", method))
	}
	for p.take(".") {
		chain := p.word()
		values, err := p.args()
		if err != nil {
			return fail(err)
		}
		if chain == "pretty" || chain == "toArray" {
			if len(values) != 0 {
				return fail(fmt.Errorf("%s takes no arguments", chain))
			}
			continue
		}
		key := map[string]string{"sort": "sort", "skip": "skip", "limit": "limit", "maxTimeMS": "maxTimeMs"}[chain]
		if key == "" || len(values) != 1 || (path != "/documents/find" && !(path == "/documents/aggregate" && key == "maxTimeMs")) {
			return fail(fmt.Errorf("unsupported chained method %q for %s", chain, method))
		}
		input[key] = values[0]
	}
	p.take(";")
	p.space()
	if p.at != len(p.text) {
		return fail(fmt.Errorf("unexpected text after MongoDB command"))
	}
	return path, input, nil
}

func shellMongoComplete(source string) bool {
	var stack []rune
	var quote rune
	escaped := false
	for _, r := range source {
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
		case '(', '[', '{':
			stack = append(stack, r)
		case ')', ']', '}':
			if len(stack) == 0 {
				return true
			}
			stack = stack[:len(stack)-1]
		}
	}
	return quote == 0 && len(stack) == 0
}
