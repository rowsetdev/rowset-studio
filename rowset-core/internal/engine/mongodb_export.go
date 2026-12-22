package engine

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// MongoExportInput names the collection and optional filter of a whole-
// collection export, as Compass's Export Collection does.
type MongoExportInput struct {
	Collection string
	Filter     json.RawMessage
	Format     string // json or csv
	// Limit caps the documents written (the row limit policy); 0 is all.
	Limit int
}

// MongoExport streams every matching document to out: a JSON array of
// relaxed Extended JSON documents, or CSV with one column per top-level
// field in the order fields first appear. CSV needs every field before its
// header, so the documents go through a temporary file first. It returns
// the documents written and whether the limit cut the export short.
func (m *Manager) MongoExport(ctx context.Context, connection Connection, input MongoExportInput, out io.Writer) (int, bool, error) {
	if strings.TrimSpace(input.Collection) == "" || strings.ContainsRune(input.Collection, 0) {
		return 0, false, errors.New("collection is required")
	}
	if input.Format != "json" && input.Format != "csv" {
		return 0, false, errors.New("MongoDB exports JSON or CSV")
	}
	filter, err := ParseMongoFilter(input.Filter)
	if err != nil {
		return 0, false, err
	}
	client, release, err := mongoClient(ctx, connection)
	if err != nil {
		return 0, false, err
	}
	defer release()
	opts := options.Find().SetSort(bson.D{{Key: "_id", Value: 1}})
	if input.Limit > 0 {
		opts.SetLimit(int64(input.Limit) + 1)
	}
	cursor, err := client.Database(connection.Database).Collection(input.Collection).Find(ctx, filter, opts)
	if err != nil {
		return 0, false, plainServerHint(connection, err)
	}
	defer cursor.Close(ctx)
	next := func() (bson.Raw, bool, error) {
		if !cursor.Next(ctx) {
			return nil, false, cursor.Err()
		}
		return cursor.Current, true, nil
	}
	if input.Format == "json" {
		return writeMongoJSON(out, next, input.Limit)
	}
	return writeMongoCSV(out, next, input.Limit)
}

func writeMongoJSON(out io.Writer, next func() (bson.Raw, bool, error), limit int) (int, bool, error) {
	buffered := bufio.NewWriter(out)
	count := 0
	if _, err := buffered.WriteString("["); err != nil {
		return 0, false, err
	}
	for {
		doc, ok, err := next()
		if err != nil {
			return count, false, err
		}
		if !ok {
			break
		}
		if limit > 0 && count == limit {
			_, _ = buffered.WriteString("\n]\n")
			return count, true, buffered.Flush()
		}
		text, err := bson.MarshalExtJSON(doc, false, false)
		if err != nil {
			return count, false, err
		}
		separator := ",\n"
		if count == 0 {
			separator = "\n"
		}
		if _, err := buffered.WriteString(separator); err != nil {
			return count, false, err
		}
		if _, err := buffered.Write(text); err != nil {
			return count, false, err
		}
		count++
	}
	if _, err := buffered.WriteString("\n]\n"); err != nil {
		return count, false, err
	}
	return count, false, buffered.Flush()
}

func writeMongoCSV(out io.Writer, next func() (bson.Raw, bool, error), limit int) (int, bool, error) {
	spool, err := os.CreateTemp("", "rowset-mongo-export-*")
	if err != nil {
		return 0, false, err
	}
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spool.Name())
	}()
	spooled := bufio.NewWriter(spool)
	var fields []string
	seen := map[string]bool{}
	count, truncated := 0, false
	for {
		doc, ok, err := next()
		if err != nil {
			return count, false, err
		}
		if !ok {
			break
		}
		if limit > 0 && count == limit {
			truncated = true
			break
		}
		elements, err := doc.Elements()
		if err != nil {
			return count, false, err
		}
		for _, element := range elements {
			if key := element.Key(); !seen[key] {
				seen[key] = true
				fields = append(fields, key)
			}
		}
		// Length-prefixed raw BSON, read back in the second pass.
		if _, err := spooled.Write(doc); err != nil {
			return count, false, err
		}
		count++
	}
	if err := spooled.Flush(); err != nil {
		return count, false, err
	}
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		return count, false, err
	}
	buffered := bufio.NewWriter(out)
	_, _ = buffered.WriteString("\ufeff") // as every other CSV export, for Excel
	writer := csv.NewWriter(buffered)
	if err := writer.Write(fields); err != nil {
		return count, false, err
	}
	reader := bufio.NewReader(spool)
	record := make([]string, len(fields))
	for written := 0; written < count; written++ {
		doc, err := bson.ReadDocument(reader)
		if err != nil {
			return written, false, fmt.Errorf("reading the export spool: %w", err)
		}
		for index, field := range fields {
			record[index] = mongoCSVCell(doc.Lookup(field))
		}
		if err := writer.Write(record); err != nil {
			return written, false, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return count, false, err
	}
	return count, truncated, buffered.Flush()
}

// mongoCSVCell writes a missing field and null as an empty cell, text and
// numbers as they read, an ObjectId as its hex, a date as RFC 3339, and
// documents and arrays as relaxed Extended JSON.
func mongoCSVCell(value bson.RawValue) string {
	switch value.Type {
	case 0, bson.TypeNull, bson.TypeUndefined:
		return ""
	case bson.TypeString:
		return value.StringValue()
	case bson.TypeObjectID:
		return value.ObjectID().Hex()
	case bson.TypeBoolean:
		return fmt.Sprint(value.Boolean())
	case bson.TypeInt32:
		return fmt.Sprint(value.Int32())
	case bson.TypeInt64:
		return fmt.Sprint(value.Int64())
	case bson.TypeDouble:
		return fmt.Sprint(value.Double())
	case bson.TypeDecimal128:
		return value.Decimal128().String()
	case bson.TypeDateTime:
		return time.UnixMilli(value.DateTime()).UTC().Format(time.RFC3339Nano)
	}
	text, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, false, false)
	if err != nil {
		return value.String()
	}
	// {"v":…} → …
	return strings.TrimSuffix(strings.TrimPrefix(string(text), `{"v":`), "}")
}
