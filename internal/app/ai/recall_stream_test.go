package ai_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

func TestStreamChatCarriesInitialRecallOutcome(t *testing.T) {
	for _, tc := range []struct {
		status  appai.RecallStatus
		failure error
	}{
		{appai.RecallUsed, nil}, {appai.RecallEmpty, nil}, {appai.RecallDisabled, nil},
		{appai.RecallPartial, memorusclient.ErrPartialRecall},
		{appai.RecallTimeout, context.DeadlineExceeded},
		{appai.RecallUnavailable, memorusclient.ErrUnavailable},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			o := newRoutingOrchestrator(t, &modelRecorder{})
			if tc.status != appai.RecallDisabled {
				o.WithMemory(&mockMemoryClient{searchFn: func(_ context.Context, shop, _ string, _ int) ([]memorusclient.Memory, error) {
					if tc.status == appai.RecallUsed {
						return []memorusclient.Memory{{ID: "f1", UserID: shop, Content: "Weekend hours", Score: 1}}, nil
					}
					return []memorusclient.Memory{}, tc.failure
				}})
			}
			var text string
			out, err := o.StreamChat(context.Background(), appai.ChatInput{TenantID: uuid.New(), UserMessage: "Weekend hours?"}, func(s string) { text += s })
			if err != nil || out.RecallStatus != tc.status || text == "" || text != out.AssistantText {
				t.Fatalf("out=%+v chunk=%q err=%v", out, text, err)
			}
		})
	}
}
