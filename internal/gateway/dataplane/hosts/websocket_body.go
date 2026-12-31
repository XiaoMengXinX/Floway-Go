package hosts

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// WTF-8 lone surrogates and their TextEncoder replacement both occupy three bytes.
func webSocketMessageUTF8ReachesThreshold(m httpx.Message, threshold int) bool {
	if m.Binary {
		return len(m.Data) >= threshold
	}
	return len(m.Text) >= threshold
}

func webSocketMessageUTF8Chunks(m httpx.Message, chunkBytes int) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		if chunkBytes < 4 || int64(chunkBytes) > 1<<53-1 {
			yield(nil, jsonx.RangeErrorf("chunkBytes must be a safe integer >= 4 (got %d)", chunkBytes))
			return
		}
		if m.Binary {
			for data := m.Data; len(data) > 0; {
				n := min(chunkBytes, len(data))
				if !yield(data[:n:n], nil) {
					return
				}
				data = data[n:]
			}
			return
		}
		for text := m.Text; len(text) > 0; {
			n := min(chunkBytes, len(text))
			for n < len(text) && !utf8.RuneStart(text[n]) {
				n--
			}
			if !yield([]byte(jsonx.ToWellFormed(text[:n])), nil) {
				return
			}
			text = text[n:]
		}
	}
}

func discardTurnDump(ctx context.Context, d *dump.DumpAccumulator) {
	if d != nil {
		if err := d.Discard(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "[dump] staged discard failed:", err)
		}
	}
}

func (o *inboundOffload) parseMessage(ctx context.Context, m httpx.Message, d *dump.DumpAccumulator, pool *connectionPacks) (result common.JSONTurn, err error) {
	var parser *jsonx.SpillParser
	var writer *dump.InboundWriter
	defer func() {
		if err == nil {
			return
		}
		if parser != nil {
			parser.Abort(err)
		}
		o.discard(ctx, err)
		if writer != nil {
			writer.Fail(err)
		}
		if _, ok := errors.AsType[*jsonx.StreamParseError](err); ok {
			discardTurnDump(context.WithoutCancel(ctx), d)
			result = common.JSONTurn{ParseError: err}
			err = nil
		}
	}()
	if o.schema != nil && webSocketMessageUTF8ReachesThreshold(m, offloadBodyThreshold) {
		parser, err = o.start(ctx)
		if err != nil {
			return result, err
		}
	}
	if parser == nil {
		result.Value, err = jsonx.ParseDetached(common.WebSocketMessageText(m))
		if err != nil {
			discardTurnDump(context.WithoutCancel(ctx), d)
			return common.JSONTurn{ParseError: err}, nil
		}
		if d == nil {
			return result, nil
		}
	}
	if d != nil {
		writer = d.BeginRequestBody("application/json")
	}
	for chunk, e := range webSocketMessageUTF8Chunks(m, 64<<10) {
		if e != nil {
			return result, e
		}
		if parser != nil {
			if err = parser.Feed(chunk); err != nil {
				return result, err
			}
		}
		if writer != nil {
			writer.Write(chunk)
		}
	}
	if writer != nil {
		finished := writer
		writer = nil
		finished.Finish()
	}
	if parser != nil {
		result.Value, err = parser.Finish()
		if err != nil {
			return result, err
		}
		key, e := o.pack.Commit(ctx)
		if e != nil {
			return result, e
		}
		if key != "" {
			err = pool.register(o)
		} else {
			o.discard(ctx, nil)
		}
	}
	return result, err
}
