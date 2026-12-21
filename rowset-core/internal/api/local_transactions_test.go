package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalQuitProtectsSQLAndMongoTransactions(t *testing.T) {
	for _, kind := range []string{"SQL", "MongoDB"} {
		t.Run(kind, func(t *testing.T) {
			s := &Server{txns: map[string]*transactionEntry{}, mongoTxns: map[string]*mongoTxnEntry{}}
			if kind == "SQL" {
				s.txns["open"] = &transactionEntry{}
			} else {
				s.mongoTxns["open"] = &mongoTxnEntry{}
			}
			response := httptest.NewRecorder()
			s.localQuit(response, httptest.NewRequest("POST", "http://localhost/api/local/quit", nil))
			if response.Code != http.StatusConflict {
				t.Fatalf("%s transaction did not prevent shutdown: %d", kind, response.Code)
			}
			response = httptest.NewRecorder()
			s.localQuit(response, httptest.NewRequest("POST", "http://localhost/api/local/quit?rollback=true", nil))
			if response.Code != http.StatusNoContent {
				t.Fatal("explicit rollback shutdown should remain available")
			}
		})
	}
}
