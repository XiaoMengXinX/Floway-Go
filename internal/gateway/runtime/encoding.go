package gwruntime

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

var preferredContentEncodings = []string{"zstd", "br", "gzip", "deflate"}
var qvaluePattern = regexp.MustCompile(`^(?:0(?:\.\d{0,3})?|1(?:\.0{0,3})?)$`)

func normalizeCoding(coding string) string {
	coding = strings.ToLower(coding)
	if coding == "x-gzip" {
		return "gzip"
	}
	return coding
}

func codingPreference(entry string) (string, float64) {
	coding, params, _ := strings.Cut(entry, ";")
	coding = jsonx.Trim(coding)
	if coding == "" || strings.IndexFunc(coding, jsonx.IsSpace) >= 0 {
		return "", 0
	}
	quality := 1.0
	for param := range strings.SplitSeq(params, ";") {
		if param = jsonx.Trim(param); param == "" {
			continue
		}
		name, value, ok := strings.Cut(param, "=")
		if !ok {
			return "", 0
		}
		if strings.EqualFold(jsonx.Trim(name), "q") {
			value = jsonx.Trim(value)
			if !qvaluePattern.MatchString(value) {
				return "", 0
			}
			quality, _ = strconv.ParseFloat(value, 64)
		}
	}
	return normalizeCoding(coding), quality
}

// NegotiateContentEncoding returns the preferred available coding or "" for identity.
// Earlier available codings win ties.
func NegotiateContentEncoding(acceptEncoding string, available []string) string {
	weights := make(map[string]float64)
	for entry := range strings.SplitSeq(acceptEncoding, ",") {
		if coding, q := codingPreference(entry); coding != "" {
			weights[coding] = max(weights[coding], q)
		}
	}
	selected, best := "", 0.0
	for _, coding := range available {
		q, ok := weights[coding]
		if !ok {
			q = weights["*"]
		}
		if q > best {
			selected, best = coding, q
		}
	}
	if weights["identity"] > best {
		return ""
	}
	return selected
}

func appendVaryHeader(h http.Header, token string) {
	vary := joinedHeader(h, "Vary")
	if vary == "" {
		h.Set("Vary", token)
		return
	}
	for item := range strings.SplitSeq(vary, ",") {
		if item = jsonx.Trim(item); item == "*" || strings.EqualFold(item, token) {
			return
		}
	}
	h.Set("Vary", vary+", "+token)
}

type ResponseInit struct {
	Status     int
	StatusSet  bool // distinguishes explicit zero from an omitted status
	StatusText string
	Header     http.Header
}

type BufferedResponse struct {
	ResponseInit
	Body []byte
}

// Write sends the prepared response, retaining the headers set by middleware.
func (resp *BufferedResponse) Write(w http.ResponseWriter, r *http.Request) error {
	for k, values := range resp.Header {
		w.Header()[k] = values
	}
	w.WriteHeader(resp.Status)
	if r.Method == http.MethodHead {
		return nil
	}
	_, err := w.Write(resp.Body)
	return err
}

// EncodedJSONResponse negotiates a content coding for a complete JSON value.
func EncodedJSONResponse(headers http.Header, data jsonx.Value, init ResponseInit) (*BufferedResponse, error) {
	var body []byte
	if data != jsonx.Undefined {
		encoded, err := jsonx.Encode(data)
		if err != nil {
			return nil, err
		}
		body = encoded
	}
	if init.Status == 0 && !init.StatusSet {
		init.Status = http.StatusOK
	}
	status, err := platform.BodyResponseStatus(init.Status, init.StatusText)
	if err != nil {
		return nil, err
	}
	init.Status = status
	h := init.Header.Clone()
	if h == nil {
		h = make(http.Header)
	}
	if len(h.Values("Content-Type")) == 0 {
		h.Set("Content-Type", "application/json")
	}
	appendVaryHeader(h, "Accept-Encoding")
	if accept := joinedHeader(headers, "Accept-Encoding"); len(body) > 0 && accept != "" {
		encoders := make(map[string]func([]byte) []byte)
		for _, encoder := range platform.ContentEncoders() {
			encoders[encoder.Coding] = encoder.Encode
		}
		available := make([]string, 0, len(preferredContentEncodings))
		for _, coding := range preferredContentEncodings {
			if _, ok := encoders[coding]; ok {
				available = append(available, coding)
			}
		}
		if coding := NegotiateContentEncoding(accept, available); coding != "" {
			body = encoders[coding](body)
			h.Set("Content-Encoding", coding)
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	init.Header = h
	return &BufferedResponse{init, body}, nil
}
