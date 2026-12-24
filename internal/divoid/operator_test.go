package divoid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
)

func TestOperatorMetadataRequiresExplicitOwnershipProjection(t *testing.T) {
	for _, missing := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("fields") != operatorFields {
				t.Error("ownership projection omitted")
			}
			row := map[string]any{"id": 22, "type": "documentation", "name": "private", "rootNodeId": 9, "access": "None", "content": "approved"}
			if !missing {
				row["ownerId"] = 7
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{row}})
		}))
		client := NewClient(server.URL, "fixture-nonsecret", nil, nil)
		n, ok, err := client.OperatorNode(context.Background(), 22)
		if missing {
			if err == nil || ok {
				t.Fatal("default owner accepted")
			}
		} else if err != nil || !ok || n.OwnerID != 7 || n.RootNodeID != 9 || n.Access != 0 {
			t.Fatal(n, err)
		}
		server.Close()
	}
}
func TestOperatorDiscoveryFixesRootTypeStatusAndCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("rootNodeId") != "9" || q.Get("type") != "process-capability" || q.Get("status") != "active" || q.Get("count") != "6" || q.Get("fields") != operatorFields || q.Get("query") != "summarize document" {
			t.Error("discovery scope missing", q)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{}})
	}))
	defer server.Close()
	if _, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).FindCapabilities(context.Background(), "summarize document", 9, []string{"active"}, 6); err != nil {
		t.Fatal(err)
	}
}
func TestOperatorPrincipalUsesConfiguredRealmAndReadWriteIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/users/me" {
			t.Fatal(r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "enabled": true, "permissions": []string{"read", "write"}})
	}))
	defer server.Close()
	client := NewClient(server.URL, "fixture-nonsecret", nil, nil)
	id, err := client.OperatorPrincipal(context.Background())
	if err != nil || id != 7 || client.OperatorRealm() != server.URL {
		t.Fatal(id, err)
	}
}

func TestControlEvidenceNeverInfersAbsenceFromAnIncompletePage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("query") != "" || q.Get("name") != "Rejected process revision" || q.Get("linkedto") != "22" || q.Get("rootNodeId") != "9" || q.Get("type") != "process-feedback" {
			t.Error("rejection lookup was not exact", q)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{}, "continue": 1})
	}))
	defer server.Close()
	if _, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).TaskRecords(context.Background(), "process-feedback", 9, 22, 1, "Rejected process revision"); err == nil {
		t.Fatal("incomplete exact lookup granted absence")
	}
}

func TestControlEvidenceRejectsMissingNullOrMalformedEnvelope(t *testing.T) {
	for _, body := range []string{`{}`, `{"result":null}`, `{"result":[],"result":[],"total":0}`, `{"result":[],"total":null}`, `{"result":[]}`, `{"result":{},"total":0}`, `{"result":[null],"total":1}`, `{"result":[],"total":-1}`, `{"result":[],"total":0,"continue":-1}`, `{"result":[],"total":1}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer server.Close()
			rows, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).TaskRecords(context.Background(), "process-feedback", 9, 22, 1, "Rejected process revision")
			if err == nil {
				t.Fatalf("malformed envelope granted absence: %+v", rows)
			}
		})
	}
}
func TestControlEvidenceAcceptsExplicitCompleteEmptyAndBoundedFullPage(t *testing.T) {
	for _, body := range []string{`{"result":[],"total":0}`, `{"result":[],"total":0,"continue":null}`, `{"result":[{"id":22,"type":"process-feedback","name":"Rejected process revision","rootNodeId":9,"ownerId":7,"access":0,"content":"{}"}],"total":3,"continue":1}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer server.Close()
			if _, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).TaskRecords(context.Background(), "process-feedback", 9, 22, 1, "Rejected process revision"); err != nil {
				t.Fatal("valid exact evidence page rejected", err)
			}
		})
	}
}

func TestToolRegistrationsListEveryStatusAndPageToCompletion(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("rootNodeId") != "9" || q.Get("type") != "process-tool-registration" || q.Has("status") || q.Get("fields") != operatorFields {
			t.Error("listing scope wrong", q)
		}
		row := func(id int) map[string]any {
			return map[string]any{"id": id, "type": "process-tool-registration", "name": "tool", "rootNodeId": 9, "ownerId": 7, "access": "None", "content": "{}", "status": "retired"}
		}
		requests++
		if q.Get("continue") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{row(1), row(2)}, "continue": 2, "total": 3})
			return
		}
		if q.Get("continue") != "2" {
			t.Error("cursor not advanced", q)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{row(3)}, "total": 3})
	}))
	defer server.Close()
	rows, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).ToolRegistrations(context.Background(), 9)
	if err != nil || requests != 2 || len(rows) != 3 || rows[2].ID != 3 || rows[0].Status != "retired" {
		t.Fatalf("listing did not page to completion: %v requests=%d rows=%+v", err, requests, rows)
	}
}

func TestToolRegistrationsRefuseRowsWithoutOwnershipAndShortListings(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"no owner":      {"result": []any{map[string]any{"id": 1, "type": "process-tool-registration", "name": "tool", "rootNodeId": 9, "access": "None"}}},
		"short listing": {"result": []any{}, "total": 2},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(body) }))
		if _, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).ToolRegistrations(context.Background(), 9); err == nil {
			t.Fatalf("%s was accepted", name)
		}
		server.Close()
	}
}

func TestNamedRecordsAsksForExactlyTheNamedOpenRecords(t *testing.T) {
	var asked url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query()
		_, _ = w.Write([]byte(`{"result":[{"id":31,"type":"outbound-note","name":"Outbound note a","rootNodeId":9,"ownerId":7,"access":0,"status":"sending","content":"{}"}],"total":1}`))
	}))
	defer server.Close()
	rows, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).NamedRecords(context.Background(), "outbound-note", "Outbound note a", 9, "sending")
	want := url.Values{"type": {"outbound-note"}, "name": {"Outbound note a"}, "rootNodeId": {"9"}, "status": {"sending"}, "count": {"2"}, "fields": {operatorFields}}
	if err != nil || len(rows) != 1 || rows[0].ID != 31 || !reflect.DeepEqual(asked, want) {
		t.Fatalf("rows=%+v err=%v asked=%v", rows, err, asked)
	}
}

func TestNamedRecordsRefusesAnIncompleteAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[],"total":1}`))
	}))
	defer server.Close()
	if rows, err := NewClient(server.URL, "fixture-nonsecret", nil, nil).NamedRecords(context.Background(), "outbound-note", "Outbound note a", 9, "sending"); err == nil {
		t.Fatalf("an incomplete lookup granted absence: %+v", rows)
	}
}
