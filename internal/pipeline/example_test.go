package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

// Reply is an operation response: a scalar or a stream behind the head.
type Reply struct {
	Status int
	Body   any
}

func (r Reply) CarriedResources() []pipeline.Resource { return pipeline.ResourcesIn(r.Body) }

var (
	space = pipeline.DefineSpace()

	RequestHeaders = pipeline.NewKey[pipeline.Headers]("outbound.http.headers")
	Payload        = pipeline.NewKey[string]("payload")
	Response       = pipeline.NewKey[pipeline.Result[Reply]]("response")
)

// Tokens is what the authentication step needs from the gateway's services.
type Tokens interface {
	Token(refresh bool) string
}

type tokenStore struct{}

func (tokenStore) Token(refresh bool) string {
	if refresh {
		return "fresh"
	}
	return "stale"
}

// send stands for the terminal that performs the HTTP exchange.
var send = pipeline.MustTerminal(pipeline.TerminalDef{
	Name:     "send-http",
	Request:  pipeline.Spec{Payload.Required(), RequestHeaders.Required()},
	Response: pipeline.Spec{Response.Required()},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
		for _, h := range RequestHeaders.Get(req) {
			if h.Reveal() == "stale" {
				return pipeline.NewRecord(Response.Of(pipeline.Ok(Reply{Status: 401, Body: "expired"}))), nil
			}
		}
		words := strings.Fields(Payload.Get(req))
		body, err := pipeline.NewStream(scope, pipeline.StreamOptions{},
			func(ctx context.Context, _ *pipeline.StageScope, yield pipeline.Yield[string]) error {
				for _, word := range words {
					if ctx.Err() != nil {
						yield.Err(context.Cause(ctx))
						return nil
					}
					yield.Ok(word)
				}
				return nil
			})
		if err != nil {
			return pipeline.Record{}, err
		}
		return pipeline.NewRecord(Response.Of(pipeline.OkCarrying(Reply{Status: 200, Body: body}))), nil
	},
})

// execute runs p the way an HTTP host does and prints the response.
func execute(p *pipeline.Pipeline, req pipeline.Record) {
	compiled, err := pipeline.Compile(p)
	if err != nil {
		fmt.Println(err)
		return
	}
	host := pipeline.NewHost(context.Background(), pipeline.HostOptions{})
	defer host.DrainBackground()
	defer host.Close()

	call := host.Run(compiled, req, tokenStore{})
	defer host.Cancel(call)
	res, err := call.Wait()
	if err != nil {
		fmt.Println("panic:", err)
		return
	}
	reply := Response.Get(res)
	if reply.Err != nil {
		fmt.Println("failed:", reply.Err)
		return
	}
	stream, ok := pipeline.AsStream[string](reply.Value.Body)
	if !ok {
		fmt.Println(reply.Value.Status, reply.Value.Body)
		return
	}
	reader, err := stream.Open(host)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer reader.Discard()
	for item, err := range reader.All() {
		if err != nil {
			fmt.Println("panic:", err)
			return
		}
		fmt.Println(reply.Value.Status, item.Value, item.Err)
	}
}

// A step may call its downstream again. The first call is cancelled, which
// leaves the second as the one whose response is passed on.
func Example_retry() {
	authenticate := pipeline.MustStep(pipeline.StepDef{
		Name:     "authenticate-request",
		Request:  pipeline.Edge{Provides: pipeline.Spec{RequestHeaders.Required()}},
		Response: pipeline.Edge{Needs: pipeline.Spec{Response.Required()}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			tokens := pipeline.ServicesOf[Tokens](scope)
			attempt := func(refresh bool) *pipeline.Call {
				token := pipeline.NewSecret(tokens.Token(refresh))
				return scope.Next(req.With(RequestHeaders.Of(pipeline.Headers{pipeline.Hidden("authorization", token)})))
			}
			first := attempt(false)
			res, err := first.Wait()
			if err != nil || Response.Get(res).Value.Status != 401 {
				return res, err
			}
			if err := scope.Cancel(first); err != nil {
				return pipeline.Record{}, err
			}
			return attempt(true).Wait()
		},
	})

	execute(pipeline.MustCompose(pipeline.PipelineDef{
		Name:     "upstream",
		Spaces:   []*pipeline.Space{space},
		Request:  pipeline.Spec{Payload.Required()},
		Response: pipeline.Spec{Response.Required()},
		Stages:   []pipeline.Stage{authenticate, send},
	}), pipeline.NewRecord(Payload.Of("hello world")))
	// Output:
	// 200 hello <nil>
	// 200 world <nil>
}

// A step may replace a stream in the response by one derived from it, and answer
// a request itself if it declares so.
func Example_transform() {
	shout := pipeline.MustStep(pipeline.StepDef{
		Name:         "shout",
		Request:      pipeline.Edge{Needs: pipeline.Spec{Payload.Required()}},
		Response:     pipeline.Edge{Needs: pipeline.Spec{Response.Required()}, Provides: pipeline.Spec{Response.Required()}},
		ShortCircuit: pipeline.Spec{Response.Required()},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			if Payload.Get(req) == "" {
				return pipeline.NewRecord(Response.Of(pipeline.Err[Reply](errors.New("empty payload")))), nil
			}
			res, err := scope.Next(req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			reply := Response.Get(res)
			words, ok := pipeline.AsStream[string](reply.Value.Body)
			if !ok {
				return res, nil
			}
			reply.Value.Body, err = pipeline.TransformStream(scope, words, func(word string, out *pipeline.Emitter[string]) error {
				out.Emit(strings.ToUpper(word))
				if word == "stop" {
					out.End()
				}
				return nil
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			return res.With(Response.Of(pipeline.OkCarrying(reply.Value))), nil
		},
	})
	p := pipeline.MustCompose(pipeline.PipelineDef{
		Name:     "shouting",
		Spaces:   []*pipeline.Space{space},
		Request:  pipeline.Spec{Payload.Required(), RequestHeaders.Required()},
		Response: pipeline.Spec{Response.Required()},
		Stages:   []pipeline.Stage{shout, send},
	})
	execute(p, pipeline.NewRecord(Payload.Of("please stop now"), RequestHeaders.Of(nil)))
	execute(p, pipeline.NewRecord(Payload.Of(""), RequestHeaders.Of(nil)))
	// Output:
	// 200 PLEASE <nil>
	// 200 STOP <nil>
	// failed: empty payload
}

// A branch chooses among pipelines that are only known when the graph is
// compiled, for example one per registered upstream kind. Its targets see just
// the keys they declare.
func Example_dynamicBranch() {
	registry := map[string]*pipeline.Pipeline{
		"plain": pipeline.MustCompose(pipeline.PipelineDef{
			Name:     "plain-upstream",
			Spaces:   []*pipeline.Space{space},
			Request:  pipeline.Spec{Payload.Required(), RequestHeaders.Required()},
			Response: pipeline.Spec{Response.Required()},
			Stages:   []pipeline.Stage{send},
		}),
	}
	kind := pipeline.NewKey[string]("upstream")
	dispatch := pipeline.MustBranch(pipeline.BranchDef{
		Name:         "dispatch-upstream",
		Request:      pipeline.Spec{kind.Required()},
		Dynamic:      &pipeline.BranchEdge{Response: pipeline.Edge{Needs: pipeline.Spec{Response.Required()}}},
		ShortCircuit: pipeline.Spec{Response.Required()},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
			name := kind.Get(req)
			if !scope.HasTarget(name) {
				err := fmt.Errorf("unsupported upstream %q", name)
				return pipeline.NewRecord(Response.Of(pipeline.Err[Reply](err))), nil
			}
			return scope.To(name, req).Wait()
		},
	})
	p := pipeline.MustCompose(pipeline.PipelineDef{
		Name:     "route",
		Spaces:   []*pipeline.Space{space},
		Request:  pipeline.Spec{kind.Required(), Payload.Required(), RequestHeaders.Required()},
		Response: pipeline.Spec{Response.Required()},
		Stages: []pipeline.Stage{dispatch.MustBindFactory(func() pipeline.Targets {
			targets := pipeline.Targets{}
			for name, p := range registry {
				targets = append(targets, pipeline.BranchTarget{Key: name, Pipeline: p})
			}
			return targets
		})},
	})
	for _, name := range []string{"plain", "other"} {
		execute(p, pipeline.NewRecord(kind.Of(name), Payload.Of("hi"), RequestHeaders.Of(nil)))
	}
	// Output:
	// 200 hi <nil>
	// failed: unsupported upstream "other"
}

// A step may return before its downstream has answered, by moving the pending
// call into a stream.
func Example_earlyStream() {
	early := pipeline.MustStep(pipeline.StepDef{
		Name:         "early-stream",
		Response:     pipeline.Edge{Needs: pipeline.Spec{Response.Required()}},
		ShortCircuit: pipeline.Spec{Response.Required()},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			call := scope.Next(req)
			grace := make(chan struct{})
			close(grace) // a timer in real code
			select {
			case <-call.Done():
				return call.Wait()
			case <-grace:
			case <-ctx.Done():
			}
			body, err := pipeline.NewStream(scope, pipeline.StreamOptions{MoveCalls: []*pipeline.Call{call}},
				func(_ context.Context, scope *pipeline.StepScope, yield pipeline.Yield[string]) error {
					defer scope.Cancel(call)
					yield.Ok(": waiting")
					res, err := call.Wait()
					if err != nil {
						return err
					}
					stream, _ := pipeline.AsStream[string](Response.Get(res).Value.Body)
					reader, err := stream.Open(scope)
					if err != nil {
						return err
					}
					for item, err := range reader.All() {
						if err != nil {
							return err
						}
						yield(item)
					}
					return nil
				})
			if err != nil {
				return pipeline.Record{}, err
			}
			return pipeline.NewRecord(Response.Of(pipeline.OkCarrying(Reply{Status: 200, Body: body}))), nil
		},
	})
	release := make(chan struct{})
	slow := pipeline.MustStep(pipeline.StepDef{
		Name: "slow",
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			<-release
			return scope.Next(req).Wait()
		},
	})
	p := pipeline.MustCompose(pipeline.PipelineDef{
		Name:     "early",
		Spaces:   []*pipeline.Space{space},
		Request:  pipeline.Spec{Payload.Required(), RequestHeaders.Required()},
		Response: pipeline.Spec{Response.Required()},
		Stages:   []pipeline.Stage{early, slow, send},
	})
	compiled, err := pipeline.Compile(p)
	if err != nil {
		fmt.Println(err)
		return
	}
	host := pipeline.NewHost(context.Background(), pipeline.HostOptions{})
	call := host.Run(compiled, pipeline.NewRecord(Payload.Of("done"), RequestHeaders.Of(nil)), nil)
	res, err := call.Wait()
	if err != nil {
		fmt.Println(err)
		return
	}
	stream, _ := pipeline.AsStream[string](Response.Get(res).Value.Body)
	reader, err := stream.Open(host)
	if err != nil {
		fmt.Println(err)
		return
	}
	for item, err := range reader.All() {
		fmt.Println(item.Value, err)
		if item.Value == ": waiting" {
			close(release)
		}
	}
	fmt.Println(host.Cancel(call), host.Close())
	// Output:
	// : waiting <nil>
	// done <nil>
	// <nil> <nil>
}
