package copilot

import (
	"context"
	"math"
	"net/http"
	"testing"

	"github.com/krilor/kikka/internal/chat"
)

func TestCompleteCalculatesCostFromBillingDetails(t *testing.T) {
	const billing = `"copilot_usage":{"token_details":[
		{"token_type":"input","token_count":1000,"batch_size":1000000,"cost_per_batch":200000000000},
		{"token_type":"cache_read","token_count":3000,"batch_size":1000000,"cost_per_batch":10000000000},
		{"token_type":"cache_write","token_count":400,"batch_size":1000000,"cost_per_batch":250000000000},
		{"token_type":"output","token_count":500,"batch_size":1000,"cost_per_batch":1000000000},
		{"token_type":"other","token_count":3,"batch_size":0,"cost_per_batch":1000000000}
	]}`
	for _, tc := range []struct{ path, fields string }{
		{endpointChat, `"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":4400,"completion_tokens":500}`},
		{endpointResponses, `"output":[{"type":"message","role":"assistant"}],"usage":{"input_tokens":4400,"output_tokens":500}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("path = %s; want %s", r.URL.Path, tc.path)
				}
				writeTestResponse(t, w, `{`+tc.fields+`,`+billing+`}`)
			})
			c.endpoints = map[string][]string{"m": {tc.path}}
			resp, err := c.Complete(context.Background(), chat.Request{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			if !resp.Usage.CostReported || !(math.Abs(resp.Usage.CostCents-0.83) < 1e-12) {
				t.Errorf("usage = %+v; want a cost of 0.83 cents", resp.Usage)
			}
		})
	}
}
