package ai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
)

func TestDoneReportsOnlyKnownRecallStatus(t *testing.T) {
	for _, status := range []string{"used", "empty", "partial", "unavailable", "timeout", "disabled", "", "private detail"} {
		stub := &zzStubOrchestrator{streamOut: &appai.ChatOutput{RecallStatus: appai.RecallStatus(status)}}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat", strings.NewReader(`{"message":"hi"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		zzNewEngine(handlerai.New(stub), uuid.New(), "").ServeHTTP(rec, req)
		events := handlerai.ParseSSEEvents(rec.Body.Bytes())
		if len(events) != 1 || events[0].Event != "done" {
			t.Fatalf("unexpected events %v", events)
		}
		var data map[string]string
		if err := json.Unmarshal([]byte(events[0].Data), &data); err != nil {
			t.Fatal(err)
		}
		got, ok := data["recall_status"]
		want := status != "" && status != "private detail"
		if data["finish_reason"] != "stop" || ok != want || (ok && got != status) {
			t.Fatalf("status=%q done=%v", status, data)
		}
	}
}
