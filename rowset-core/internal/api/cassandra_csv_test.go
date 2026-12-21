package api

import (
	"testing"
	"time"
)

func TestCassandraCSVCell(t *testing.T) {
	for _, test := range []struct {
		value any
		want  string
	}{
		{nil, ""},
		{"text", "text"},
		{5, "5"},
		{[]string{"a", "b"}, `["a","b"]`},
		{map[string]int{"k": 1}, `{"k":1}`},
		{[]any{7, nil}, `[7,null]`},
		{time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC), "2026-12-22T01:02:03Z"},
	} {
		if got := cassandraCSVCell(test.value); got != test.want {
			t.Errorf("cassandraCSVCell(%#v) = %q, want %q", test.value, got, test.want)
		}
	}
}
