package agentsetup

import (
	"context"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type APIKey struct{ Name, Secret string }

type AgentSetupPublicDeps struct {
	Repository interface {
		FindByToken(context.Context, string) (*AgentSetupRecord, error)
	}
	PublicScriptBasePath string
	UserExists           func(context.Context, int64) (bool, error)
	ResolveAPIKey        func(context.Context, int64, string) (*APIKey, error)
	Now                  func() int64
	Log                  func(string, string)
}

func (d AgentSetupPublicDeps) resolveServeableLease(ctx context.Context, token string) (*RenderPrefixInput, error) {
	record, err := d.Repository.FindByToken(ctx, token)
	if err != nil || record == nil || record.ExpiresAt <= d.Now() {
		return nil, err
	}
	exists, err := d.UserExists(ctx, record.UserID)
	if err != nil || !exists {
		return nil, err
	}
	config, err := parseConfiguration(ctx, record)
	if err != nil {
		return nil, err
	}
	key, err := d.ResolveAPIKey(ctx, record.UserID, config.Field("apiKeyId").(string))
	if err != nil || key == nil {
		return nil, err
	}
	return &RenderPrefixInput{APIKey: key.Secret, APIKeyName: key.Name, Configuration: config}, nil
}

func nonCacheableHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("Expires", "0")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

func scriptResponse(w http.ResponseWriter, status int, body string) error {
	nonCacheableHeaders(w.Header())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	if body == "" {
		return nil
	}
	_, err := io.WriteString(w, jsonx.ToWellFormed(body))
	return err
}

func goFrames() string {
	var b strings.Builder
	for i := 2; ; i++ {
		pc, file, line, ok := runtime.Caller(i)
		if !ok {
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "    at %s (%s:%d)", runtime.FuncForPC(pc).Name(), file, line)
	}
	return b.String()
}

func publicErrorDiagnostics(value any, token string) string {
	if thrown, ok := value.(interface{ ThrownValue() any }); ok {
		value = thrown.ThrownValue()
	}
	err, ok := value.(error)
	if !ok {
		kind := "object"
		switch value.(type) {
		case string:
			kind = "string"
		case bool:
			kind = "boolean"
		case jsonx.Number:
			kind = "number"
		case *big.Int:
			kind = "bigint"
		default:
			if reflect.ValueOf(value).Kind() == reflect.Func {
				kind = "function"
			}
		}
		if value == jsonx.Undefined {
			kind = "undefined"
		}
		return "Thrown value type: " + kind
	}
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	var stack string
	if traced, ok := err.(interface{ Stack() string }); ok {
		stack = traced.Stack()
	} else {
		stack = goFrames()
	}
	rest := stack
	for rest != "" {
		line, tail, _ := strings.Cut(rest, "\n")
		text := strings.TrimLeftFunc(line, jsonx.IsSpace)
		if after, found := strings.CutPrefix(text, "at"); found {
			ch, _ := utf8.DecodeRuneInString(after)
			if jsonx.IsSpace(ch) {
				return name + "\n" + strings.ReplaceAll(rest, token, "[setup-token]")
			}
		}
		rest = tail
	}
	return name + "\n(stack unavailable)"
}

var tokenEscapes = regexp.MustCompile("(?:%[a-fA-F0-9]{2})+")

func decodeToken(token string) string {
	return tokenEscapes.ReplaceAllStringFunc(token, func(run string) string {
		decoded, _ := url.PathUnescape(run)
		if !utf8.ValidString(decoded) {
			return run
		}
		return decoded
	})
}

func (d AgentSetupPublicDeps) serve(w http.ResponseWriter, r *http.Request, path, token, agent, lang string) error {
	token = decodeToken(token)
	in, err := d.resolveServeableLease(r.Context(), token)
	if err == nil {
		if in == nil {
			return scriptResponse(w, 404, "")
		}
		if r.Method == http.MethodHead {
			return scriptResponse(w, 200, "")
		}
		if lang == "js" {
			if agent == "pi" {
				return scriptResponse(w, 200, SetupNodePiExtension)
			}
			return scriptResponse(w, 200, SetupNodeOmpExtension)
		}
		in.Agent = agent
		if agent == "pi" || agent == "omp" {
			in.ExtensionPath = strings.TrimSuffix(path, lang) + "js"
		}
		render := RenderShellPrefix
		if lang == "ps1" {
			render = RenderPowerShellPrefix
		}
		var prefix string
		prefix, err = render(*in)
		if err == nil {
			return scriptResponse(w, 200, prefix+SetupScriptBodies[agent][lang])
		}
	}
	message := "Agent Setup: failed to serve a public setup script"
	if lang == "js" {
		message = "Agent Setup: failed to serve the " + agent + " extension"
	}
	d.Log(message, publicErrorDiagnostics(err, token))
	nonCacheableHeaders(w.Header())
	return gwruntime.WriteJSON(w, r, 500, object("error", object("type", "internal_error")))
}

// CreateAgentSetupPublicRoutes runs before authentication. False passes the request downstream.
func CreateAgentSetupPublicRoutes(d AgentSetupPublicDeps) func(http.ResponseWriter, *http.Request) (bool, error) {
	if d.Now == nil {
		d.Now = nowMS
	}
	if d.Log == nil {
		d.Log = func(message, diagnostics string) { fmt.Fprintln(os.Stderr, message, diagnostics) }
	}
	return func(w http.ResponseWriter, r *http.Request) (bool, error) {
		path := gwruntime.RequestPath(r)
		tail, ok := strings.CutPrefix(path, d.PublicScriptBasePath+"/")
		if !ok {
			return false, nil
		}
		token, file, _ := strings.Cut(tail, "/")
		if token == "" {
			return false, nil
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			agent, lang, _ := strings.Cut(file, ".")
			_, script := SetupScriptBodies[agent][lang]
			if script || lang == "js" && (agent == "pi" || agent == "omp") {
				return true, d.serve(w, r, path, token, agent, lang)
			}
		}
		if AgentSetupTokenPrefixPattern.MatchString(token) {
			return true, scriptResponse(w, 404, "")
		}
		return false, nil
	}
}
