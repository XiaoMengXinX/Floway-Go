package server

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type eventCodec struct {
	trace   []any
	failure string
}

func (c *eventCodec) Encode(x any) (string, error) {
	c.trace = append(c.trace, []any{"encode", x})
	if x == "fail" {
		return "", errors.New("encode")
	}
	b, err := jsonx.Encode(x)
	return string(b), err
}

func (c *eventCodec) Decode(s string) (any, error) {
	c.trace = append(c.trace, []any{"decode", s})
	if s == "\"bad\"" {
		return nil, errors.New(c.failure)
	}
	return jsonx.Parse(s)
}

func eventError(err error) *jsonx.Object {
	return nodeObj("name", testvec.ErrorName(err), "message", err.Error())
}

func TestEventBroker(t *testing.T) {
	nodeVectors(t, "EventTargetChannelBroker", func(c *testvec.Case) {
		var results []*jsonx.Object
		steps := c.Field("steps").(*jsonx.Array)
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			broker := NewEventTargetChannelBroker(&eventCodec{failure: "decode failed"})
			var seqs []iter.Seq2[any, error]
			for _, v := range steps.All() {
				step := v.(string)
				switch step {
				case "abort":
					cancel()
				case "closeChannel(c)":
					broker.CloseChannel(ctx, "c", "")
				case "subscribe(c)", "subscribe(c) twice":
					seqs = append(seqs, broker.Subscribe(ctx, "c"))
					if strings.HasSuffix(step, "twice") {
						seqs = append(seqs, broker.Subscribe(ctx, "c"))
					}
				default:
					ch, payload, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(step, "publish("), ")"), ",")
					x, err := jsonx.Parse(payload)
					if err != nil {
						t.Fatal(err)
					}
					if err = broker.Publish(ctx, ch, x); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, seq := range seqs {
				var items []any
				state := "open"
				var failure error
				go func() {
					for v, e := range seq {
						if e != nil {
							state = "error"
							failure = e
							return
						}
						items = append(items, v)
					}
					state = "closed"
				}()
				synctest.Wait()
				o := nodeObj("items", jsonx.NewArray(items...), "state", state)
				if failure != nil {
					o.Set("error", eventError(failure))
				}
				results = append(results, o)
			}
		})
		if len(results) == 1 {
			c.Check(results[0], nil)
		} else {
			c.Check(results, nil)
		}
	})
	nodeVectors(t, "channelLifecycle", func(c *testvec.Case) {
		name := c.Field("name").(string)
		codec := &eventCodec{failure: "decode"}
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			b := NewEventTargetChannelBroker(codec)
			if name == "abort before subscribe" {
				cancel()
			}
			record := func(v any) { codec.trace = append(codec.trace, v) }
			publish := func(v any) {
				if err := b.Publish(ctx, "c", v); err != nil {
					record(nodeObj("error", eventError(err)))
				}
			}
			read := func(next func() (any, error, bool)) *jsonx.Object {
				v, e, ok := next()
				if e != nil {
					return nodeObj("error", eventError(e))
				}
				if !ok {
					return nodeObj("result", nodeObj("done", true))
				}
				return nodeObj("result", nodeObj("value", v, "done", false))
			}
			if name == "pending reads fail" {
				s := b.subscribe(ctx, "c")
				ch := make(chan *jsonx.Object, 2)
				go func() { ch <- read(s.next) }()
				go func() { ch <- read(s.next) }()
				synctest.Wait()
				publish("bad")
				record(<-ch)
				record(<-ch)
				record(read(s.next))
				return
			}
			seq := b.Subscribe(ctx, "c")
			next, stop := iter.Pull2(seq)
			defer stop()
			switch name {
			case "return":
				publish(jsonx.Int(1))
				next()
				stop()
				record(nodeObj("result", nodeObj("done", true, "value", "early")))
				publish(jsonx.Int(2))
				record(read(next))
			case "encode fails":
				publish("fail")
				publish(jsonx.Int(1))
				record(read(next))
			case "close then reopen":
				publish(jsonx.Int(1))
				b.CloseChannel(ctx, "c", "")
				next2, stop2 := iter.Pull2(b.Subscribe(ctx, "c"))
				defer stop2()
				publish(jsonx.Int(2))
				record(read(next))
				record(read(next))
				record(read(next2))
			case "abort before subscribe":
				publish(jsonx.Int(1))
				record(read(next))
			}
		})
		c.Check(codec.trace, nil)
	})
}

func TestBrokerReentrantClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var broker *EventTargetChannelBroker[any]
		codec := &callbackCodec{decode: func(string) (any, error) {
			_ = broker.CloseChannel(context.Background(), "c", "")
			return "frame", nil
		}}
		broker = NewEventTargetChannelBroker[any](codec)
		seq := broker.Subscribe(t.Context(), "c")
		done := make(chan bool, 1)
		go func() {
			for range seq {
			}
			done <- true
		}()
		synctest.Wait()
		if err := broker.Publish(t.Context(), "c", "x"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("subscription did not finish after reentrant close")
		}
	})
}

func TestBrokerSecondIteratorLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broker := NewEventTargetChannelBroker(&eventCodec{})
		seq := broker.Subscribe(t.Context(), "c")
		first := make(chan any, 2)
		done := make(chan bool, 1)
		go func() {
			for value := range seq {
				first <- value
			}
			done <- true
		}()
		synctest.Wait()
		if err := broker.Publish(t.Context(), "c", jsonx.Int(1)); err != nil {
			t.Fatal(err)
		}
		if got := <-first; got != jsonx.Int(1) {
			t.Fatalf("first value = %v", got)
		}
		var secondErr error
		seq(func(_ any, err error) bool {
			secondErr = err
			return false
		})
		if secondErr == nil {
			t.Fatal("second iterator did not fail")
		}
		if got, ok := secondErr.(*httpx.SystemError); !ok || got.Name != "TypeError" || got.Code != "ERR_INVALID_STATE" || got.Message != "Invalid state: ReadableStream is locked" {
			t.Fatalf("second iterator error = %#v", secondErr)
		}
		if err := broker.Publish(t.Context(), "c", jsonx.Int(2)); err != nil {
			t.Fatal(err)
		}
		if got := <-first; got != jsonx.Int(2) {
			t.Fatalf("second value = %v", got)
		}
		_ = broker.CloseChannel(t.Context(), "c", "")
		<-done
	})
}

type callbackCodec struct {
	decode func(string) (any, error)
}

func (c *callbackCodec) Encode(value any) (string, error) { return "frame", nil }
func (c *callbackCodec) Decode(text string) (any, error)  { return c.decode(text) }

func TestBrokerReiterateAfterError(t *testing.T) {
	broker := NewEventTargetChannelBroker[any](&eventCodec{failure: "decode failed"})
	ctx := t.Context()
	seq := broker.Subscribe(ctx, "c")
	if err := broker.Publish(ctx, "c", jsonx.Int(1)); err != nil {
		t.Fatal(err)
	}
	if err := broker.Publish(ctx, "c", "bad"); err != nil {
		t.Fatal(err)
	}
	collect := func() ([]any, error) {
		var items []any
		for value, err := range seq {
			if err != nil {
				return items, err
			}
			items = append(items, value)
		}
		return items, nil
	}
	items, err := collect()
	if err == nil || err.Error() != "decode failed" || len(items) != 1 || items[0] != jsonx.Int(1) {
		t.Fatalf("first range = %v, %v", items, err)
	}
	items, err = collect()
	if err == nil || err.Error() != "decode failed" || len(items) != 0 {
		t.Fatalf("second range = %v, %v", items, err)
	}
}

func TestBrokerReiterateAfterWaitingError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broker := NewEventTargetChannelBroker[any](&eventCodec{failure: "decode failed"})
		ctx := t.Context()
		seq := broker.Subscribe(ctx, "c")
		type outcome struct {
			items []any
			err   error
		}
		collect := func() ([]any, error) {
			var items []any
			for value, err := range seq {
				if err != nil {
					return items, err
				}
				items = append(items, value)
			}
			return items, nil
		}
		first := make(chan outcome, 1)
		go func() {
			items, err := collect()
			first <- outcome{items, err}
		}()
		synctest.Wait()
		if err := broker.Publish(ctx, "c", jsonx.Int(1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := broker.Publish(ctx, "c", "bad"); err != nil {
			t.Fatal(err)
		}
		result := <-first
		if result.err == nil || result.err.Error() != "decode failed" || len(result.items) != 1 || result.items[0] != jsonx.Int(1) {
			t.Fatalf("first range = %v, %v", result.items, result.err)
		}
		items, err := collect()
		if err == nil || err.Error() != "decode failed" || len(items) != 0 {
			t.Fatalf("second range = %v, %v", items, err)
		}
	})
}
