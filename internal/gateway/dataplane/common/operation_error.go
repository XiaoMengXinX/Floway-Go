package common

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type AbortError struct{}

func (*AbortError) Error() string     { return "Stream aborted" }
func (*AbortError) ErrorName() string { return "AbortError" }

func streamAbort(e error) (error, bool) {
	switch e := e.(type) {
	case *protocol.StreamError:
		if e.Kind == protocol.StreamAborted {
			return e.Cause, true
		}
		if e.Kind == protocol.StreamTransport {
			if t, ok := e.Cause.(*core.TransportFailure); ok && t.Kind == core.FailureAborted {
				return t.Cause, true
			}
		}
	case *core.TransportFailure:
		if e.Kind == core.FailureAborted {
			return e.Cause, true
		}
	}
	return nil, false
}

func IsAbortedOperationStreamError(e error) bool { _, ok := streamAbort(e); return ok }
func AbortedOperationStreamReason(e error) error { reason, _ := streamAbort(e); return reason }

func OperationStreamErrorToError(e error) error {
	if reason, ok := streamAbort(e); ok {
		if _, thrown := reason.(*pipeline.Thrown); reason == nil || thrown {
			return &AbortError{}
		}
		return reason
	}
	if s, ok := e.(*protocol.StreamError); ok {
		switch s.Kind {
		case protocol.StreamTransport:
			if transport, ok := s.Cause.(*core.TransportFailure); ok {
				return transport.Cause
			}
			return s.Cause
		case protocol.StreamParse:
			if _, thrown := s.Cause.(*pipeline.Thrown); !thrown && s.Cause != nil {
				return jsonx.WithCause(errors.New(s.Message), s.Cause)
			}
		}
		return errors.New(s.Message)
	}
	return e
}
