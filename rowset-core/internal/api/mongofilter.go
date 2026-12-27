package api

import (
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// mongoReach is how much of a collection a filter selects, as far as the
// filter alone tells.
type mongoReach int

const (
	mongoUnknown mongoReach = iota // not something Rowset reads, such as $expr
	mongoAll                       // every document: {}, {_id: {$exists: true}}
	mongoNone                      // no document: {n: {$in: []}}
	mongoSome                      // a real condition
)

// mongoFilterHasPredicate reports whether a filter is a real condition. A
// filter that every document passes is the WHERE 1=1 of MongoDB and counts
// as no filter, and so does one Rowset cannot read.
func mongoFilterHasPredicate(filter bson.D) bool {
	reach := mongoFilterReach(filter)
	return reach == mongoSome || reach == mongoNone
}

// A match in a facet only limits that branch; it does not scope the read of
// the collection. Only effective top-level matches count as a predicate.
func mongoPipelineHasPredicate(pipeline bson.A) bool {
	for _, raw := range pipeline {
		stage, _ := raw.(bson.D)
		for _, entry := range stage {
			if match, ok := entry.Value.(bson.D); entry.Key == "$match" && ok && mongoFilterHasPredicate(match) {
				return true
			}
		}
	}
	return false
}

func mongoFilterReach(filter bson.D) mongoReach {
	parts := make([]mongoReach, 0, len(filter))
	for _, entry := range filter {
		if !strings.HasPrefix(entry.Key, "$") {
			parts = append(parts, mongoFieldReach(entry.Key, entry.Value))
			continue
		}
		clauses, ok := entry.Value.(bson.A)
		if !ok || len(clauses) == 0 {
			parts = append(parts, mongoUnknown)
			continue
		}
		reaches := make([]mongoReach, len(clauses))
		for index, clause := range clauses {
			if doc, ok := clause.(bson.D); ok {
				reaches[index] = mongoFilterReach(doc)
			}
		}
		switch entry.Key {
		case "$and":
			parts = append(parts, mongoAnd(reaches))
		case "$or":
			parts = append(parts, mongoOr(reaches))
		case "$nor":
			parts = append(parts, mongoNot(mongoOr(reaches)))
		default:
			parts = append(parts, mongoUnknown)
		}
	}
	return mongoAnd(parts)
}

// mongoFieldReach reads one field's condition. _id is on every document and
// never null, so conditions that only ask for that select everything.
func mongoFieldReach(field string, value any) mongoReach {
	if regex, ok := value.(bson.Regex); ok {
		return mongoPatternReach(regex.Pattern)
	}
	operators, ok := value.(bson.D)
	if !ok || len(operators) == 0 || !strings.HasPrefix(operators[0].Key, "$") {
		if value == nil && field == "_id" {
			return mongoNone
		}
		return mongoSome
	}
	isID := field == "_id"
	parts := make([]mongoReach, 0, len(operators))
	for _, operator := range operators {
		reach := mongoSome
		switch operator.Key {
		case "$exists":
			if isID {
				reach = mongoAll
				if mongoFalse(operator.Value) {
					reach = mongoNone
				}
			}
		case "$eq":
			reach = mongoFieldReach(field, bson.D{{Key: "$in", Value: bson.A{operator.Value}}})
		case "$ne":
			reach = mongoFieldReach(field, bson.D{{Key: "$nin", Value: bson.A{operator.Value}}})
		case "$in", "$nin":
			reach = mongoNone
			if values, ok := operator.Value.(bson.A); !ok {
				reach = mongoSome
			} else {
				for _, item := range values {
					if !isID || item != nil {
						reach = mongoSome
					}
				}
			}
			if operator.Key == "$nin" {
				reach = mongoNot(reach)
			}
		case "$all":
			if values, ok := operator.Value.(bson.A); ok && len(values) == 0 {
				reach = mongoNone
			}
		case "$gt", "$gte":
			if _, lowest := operator.Value.(bson.MinKey); lowest {
				reach = mongoAll
			}
		case "$lt", "$lte":
			if _, highest := operator.Value.(bson.MaxKey); highest {
				reach = mongoAll
			}
		case "$regex":
			switch pattern := operator.Value.(type) {
			case string:
				reach = mongoPatternReach(pattern)
			case bson.Regex:
				reach = mongoPatternReach(pattern.Pattern)
			}
		case "$options", "$comment":
			continue
		case "$not":
			reach = mongoNot(mongoFieldReach(field, operator.Value))
		}
		parts = append(parts, reach)
	}
	return mongoAnd(parts)
}

// mongoPatternReach reads a regular expression: "" and ".*" match any text.
func mongoPatternReach(pattern string) mongoReach {
	if pattern != "^$" && strings.Trim(pattern, "^$.*") == "" {
		return mongoAll
	}
	return mongoSome
}

func mongoFalse(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case bool:
		return !value
	case int32:
		return value == 0
	case int64:
		return value == 0
	case float64:
		return value == 0
	}
	return false
}

func mongoAnd(parts []mongoReach) mongoReach {
	result := mongoAll
	for _, part := range parts {
		switch {
		case part == mongoNone:
			return mongoNone
		case part == mongoSome:
			result = mongoSome
		case part == mongoUnknown && result == mongoAll:
			result = mongoUnknown
		}
	}
	return result
}

func mongoOr(parts []mongoReach) mongoReach {
	result := mongoNone
	for _, part := range parts {
		switch {
		case part == mongoAll || part == mongoUnknown:
			return part
		case part == mongoSome:
			result = mongoSome
		}
	}
	return result
}

func mongoNot(reach mongoReach) mongoReach {
	switch reach {
	case mongoAll:
		return mongoNone
	case mongoNone:
		return mongoAll
	}
	return reach
}
