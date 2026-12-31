package core

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func TestQuotaResponseHead(t *testing.T) {
	head := ResponseHead{Status: 200}
	for _, tc := range []struct {
		name           string
		result         OperationResult
		standard, kimi int
	}{
		{"decoded", OperationOK(head, nil), 200, 200},
		{"undecodable", RawErrorResult(head, common.BufferedHTTPBody{}), 0, 0},
		{"read failure", TransportErrorResult(nil, &head), 0, 0},
		{"no response", TransportErrorResult(nil, nil), 0, 0},
		{"forbidden", ProtocolErrorResult(403, nil, nil), 0, 403},
		{"rate limited", RawErrorResult(ResponseHead{Status: 429}, common.BufferedHTTPBody{}), 429, 429},
		{"server error", ProtocolErrorResult(500, nil, nil), 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(want int, statuses ...int) {
				t.Helper()
				got := QuotaResponseHead(tc.result, statuses...)
				if want == 0 && got != nil || want != 0 && (got == nil || got.Status != want) {
					t.Errorf("statuses %v: got %+v, want status %d", statuses, got, want)
				}
			}
			check(tc.standard, 429)
			check(tc.kimi, 403, 429)
		})
	}
}
