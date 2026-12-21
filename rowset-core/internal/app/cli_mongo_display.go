package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

var mongoDisplayKey = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

func mongoDisplayString(value string) string {
	quoted := strconv.Quote(value)
	return "'" + strings.ReplaceAll(strings.ReplaceAll(quoted[1:len(quoted)-1], `\"`, `"`), "'", `\'`) + "'"
}

// Decode BSON's canonical Extended JSON for display only. Exported rows retain
// their original JSON values; this renderer never evaluates JavaScript.
func mongoDisplayDocument(raw json.RawMessage) (bson.D, error) {
	var value bson.D
	err := bson.UnmarshalExtJSON(raw, false, &value)
	return value, err
}

func mongoDisplayValue(value any, depth int) string {
	pad := strings.Repeat("  ", depth)
	switch value := value.(type) {
	case nil:
		return "null"
	case string:
		return mongoDisplayString(value)
	case bool:
		return strconv.FormatBool(value)
	case int32:
		return strconv.FormatInt(int64(value), 10)
	case int64:
		return "Long(" + mongoDisplayString(strconv.FormatInt(value, 10)) + ")"
	case float64:
		if math.IsInf(value, 1) {
			return "Infinity"
		}
		if math.IsInf(value, -1) {
			return "-Infinity"
		}
		if math.IsNaN(value) {
			return "NaN"
		}
		return strconv.FormatFloat(value, 'g', -1, 64)
	case bson.ObjectID:
		return "ObjectId(" + mongoDisplayString(value.Hex()) + ")"
	case bson.DateTime:
		return "ISODate(" + mongoDisplayString(value.Time().UTC().Format("2006-01-02T15:04:05.000Z")) + ")"
	case time.Time:
		return "ISODate(" + mongoDisplayString(value.UTC().Format("2006-01-02T15:04:05.000Z")) + ")"
	case bson.Decimal128:
		return "Decimal128(" + mongoDisplayString(value.String()) + ")"
	case bson.Binary:
		return fmt.Sprintf("Binary.createFromBase64(%s, %d)", mongoDisplayString(base64.StdEncoding.EncodeToString(value.Data)), value.Subtype)
	case bson.Regex:
		return "BSONRegExp(" + mongoDisplayString(value.Pattern) + ", " + mongoDisplayString(value.Options) + ")"
	case bson.Timestamp:
		return fmt.Sprintf("Timestamp({ t: %d, i: %d })", value.T, value.I)
	case bson.MinKey:
		return "MinKey()"
	case bson.MaxKey:
		return "MaxKey()"
	case bson.Undefined:
		return "undefined"
	case bson.Symbol:
		return "Symbol(" + mongoDisplayString(string(value)) + ")"
	case bson.JavaScript:
		return "Code(" + mongoDisplayString(string(value)) + ")"
	case bson.CodeWithScope:
		return "Code(" + mongoDisplayString(string(value.Code)) + ", " + mongoDisplayValue(value.Scope, depth) + ")"
	case bson.DBPointer:
		return "DBRef(" + mongoDisplayString(value.DB) + ", " + mongoDisplayValue(value.Pointer, depth) + ")"
	case bson.D:
		if len(value) == 0 {
			return "{}"
		}
		parts := make([]string, 0, len(value))
		for _, field := range value {
			key := field.Key
			if !mongoDisplayKey.MatchString(key) {
				key = mongoDisplayString(key)
			}
			parts = append(parts, pad+"  "+key+": "+mongoDisplayValue(field.Value, depth+1))
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + pad + "}"
	case bson.A:
		if len(value) == 0 {
			return "[]"
		}
		parts := make([]string, len(value))
		multiline := false
		for i, item := range value {
			parts[i] = mongoDisplayValue(item, depth+1)
			multiline = multiline || strings.Contains(parts[i], "\n")
		}
		joined := "[ " + strings.Join(parts, ", ") + " ]"
		if !multiline && len(joined) < 80 {
			return joined
		}
		for i := range parts {
			parts[i] = pad + "  " + parts[i]
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + pad + "]"
	default:
		// Internal acknowledgement counters use Go ints; uncommon BSON types
		// remain escaped rather than sending control characters to the terminal.
		switch v := value.(type) {
		case int:
			return strconv.Itoa(v)
		case json.Number:
			return v.String()
		}
		return mongoDisplayString(fmt.Sprint(value))
	}
}

func mongoDisplayDocuments(documents []json.RawMessage, single bool) (string, error) {
	values := make(bson.A, 0, len(documents))
	for _, raw := range documents {
		value, err := mongoDisplayDocument(raw)
		if err != nil {
			return "", err
		}
		values = append(values, value)
	}
	if single {
		if len(values) == 0 {
			return "null\n", nil
		}
		return mongoDisplayValue(values[0], 0) + "\n", nil
	}
	return mongoDisplayValue(values, 0) + "\n", nil
}

func mongoNativeMethod(source string) string {
	p := mongoShellParser{text: strings.TrimSpace(source)}
	if p.word() != "db" || !p.take(".") {
		return ""
	}
	name := p.word()
	if name == "getCollection" {
		if _, err := p.args(); err != nil {
			return ""
		}
	}
	if !p.take(".") {
		return ""
	}
	return p.word()
}

func mongoDisplayScalar(value any) any {
	encoded, err := json.Marshal(map[string]any{"value": value})
	if err != nil {
		return value
	}
	document, err := mongoDisplayDocument(encoded)
	if err != nil || len(document) == 0 {
		return value
	}
	return document[0].Value
}

func mongoMetadataDisplay(command string, result *cliResult) {
	column := 0
	switch command {
	case "show collections", "show tables", "db.getcollectionnames()":
		column = 1
	case "show dbs", "show databases", "db", "db.getname()":
	default:
		return
	}
	values := bson.A{}
	for _, row := range result.Rows {
		if len(row) > column {
			values = append(values, row[column])
		}
	}
	if command == "db.getcollectionnames()" {
		result.displayText = mongoDisplayValue(values, 0) + "\n"
		return
	}
	if command == "db.getname()" && len(values) > 0 {
		result.displayText = mongoDisplayValue(values[0], 0) + "\n"
		return
	}
	var lines []string
	for _, value := range values {
		lines = append(lines, terminalCell(fmt.Sprint(value)))
	}
	result.displayText = strings.Join(lines, "\n") + "\n"
}

// mongoScalarResult shows a count or distinct the way mongosh does: the
// number, or the array of values, rather than the one aggregate document
// the server computed it in.
func mongoScalarResult(method string, documents []json.RawMessage) (string, any, bool) {
	field := map[string]string{"countDocuments": "count", "estimatedDocumentCount": "count", "distinct": "values"}[method]
	if field == "" || len(documents) > 1 {
		return "", nil, false
	}
	var value any = int32(0)
	if field == "values" {
		value = bson.A{}
	}
	if len(documents) == 1 {
		var document bson.D
		if bson.UnmarshalExtJSON(documents[0], true, &document) != nil {
			return "", nil, false
		}
		for _, element := range document {
			if element.Key == field {
				value = element.Value
			}
		}
	}
	plain, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, false, false)
	if err != nil {
		return "", nil, false
	}
	var row map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(plain)))
	decoder.UseNumber()
	if decoder.Decode(&row) != nil {
		return "", nil, false
	}
	return mongoDisplayValue(value, 0) + "\n", row["v"], true
}
