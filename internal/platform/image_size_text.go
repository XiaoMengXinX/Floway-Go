package platform

import (
	"bytes"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func matchPNM(r *imageReader) bool {
	return len(r.data) >= 2 && r.data[0] == 'P' && (r.data[1] >= '1' && r.data[1] <= '7' || r.data[1] == 'F')
}

func sizePNM(r *imageReader) (ImageSize, bool) {
	if r.data[1] == '7' {
		return sizePAM(r.data)
	}
	var tokens []string
	var token []byte
	comment := false
	for _, c := range r.data[2:] {
		switch {
		case comment:
			comment = c != '\n' && c != '\r'
		case c == '#':
			comment = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if len(token) > 0 {
				tokens, token = append(tokens, string(token)), nil
			}
		default:
			token = append(token, c)
		}
		if len(tokens) == 2 {
			break
		}
	}
	if len(token) > 0 {
		tokens = append(tokens, string(token))
	}
	if len(tokens) < 2 {
		return ImageSize{}, false
	}
	return ImageSize{parseLeadingInt(tokens[0]), parseLeadingInt(tokens[1])}, true
}

func sizePAM(data []byte) (ImageSize, bool) {
	const maxLine = 16
	truthy := func(x float64) bool { return x != 0 && !math.IsNaN(x) }
	var line []byte
	skipLine := false
	var size ImageSize
	for _, b := range data {
		if b != '\n' && b != '\r' {
			if len(line) < maxLine {
				line = append(line, b)
			} else {
				skipLine = true
			}
			continue
		}
		if len(line) > 0 && !skipLine {
			if at := bytes.IndexByte(line, ' '); at > 0 && at+1 < len(line) {
				rest := line[at+1:]
				if end := bytes.IndexByte(rest, ' '); end >= 0 {
					rest = rest[:end]
				}
				if len(rest) > 0 {
					switch strings.ToLower(latin1(line[:at])) {
					case "width":
						size.Width = parseLeadingInt(latin1(rest))
					case "height":
						size.Height = parseLeadingInt(latin1(rest))
					}
				}
			}
		}
		line = line[:0]
		skipLine = false
		if truthy(size.Height) && truthy(size.Width) {
			return size, true
		}
	}
	return ImageSize{}, false
}

func latin1(data []byte) string {
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes)
}

var leadingInt = regexp.MustCompile(`^[+-]?[0-9]+`)

// parseLeadingInt is JavaScript's parseInt with a radix of 10.
func parseLeadingInt(text string) float64 {
	value, err := strconv.ParseFloat(leadingInt.FindString(jsonx.Trim(text)), 64)
	if err != nil && !math.IsInf(value, 0) {
		return math.NaN()
	}
	return value
}

// jsSpace is what \s matches in JavaScript.
const jsSpace = `\t\n\v\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

var (
	svgTag       = regexp.MustCompile(`<svg[` + jsSpace + `](?:[^>"']|"[^"]*"|'[^']*')*>`)
	svgWidth     = regexp.MustCompile(`[` + jsSpace + `]width=(?:"([^%]+?)"|'([^%]+?)')`)
	svgHeight    = regexp.MustCompile(`[` + jsSpace + `]height=(?:"([^%]+?)"|'([^%]+?)')`)
	svgViewBox   = regexp.MustCompile(`(?i)[` + jsSpace + `]viewBox=(?:"([^\n\r\x{2028}\x{2029}]+?)"|'([^\n\r\x{2028}\x{2029}]+?)')`)
	svgSeparator = regexp.MustCompile(`[,` + jsSpace + `]+`)
	svgLength    = regexp.MustCompile(`^([0-9.]+(?:e[0-9]+)?)(px|in|cm|mm|m|pt|pc|em|ex)?$`)
)

var svgUnits = func() map[string]float64 {
	// Variables, because constants would not be rounded after each step.
	inch, centimeters := 96.0, 2.54
	centimeter := inch / centimeters
	return map[string]float64{
		"": 1, "px": 1, "em": 16, "ex": 8,
		"in": inch, "cm": centimeter, "mm": centimeter / 10, "m": centimeter * 100,
		"pt": inch / 72, "pc": inch / 72 / 12,
	}
}()

func matchSVG(r *imageReader) bool { return svgTag.Match(r.data[:min(len(r.data), 1000)]) }

func sizeSVG(r *imageReader) (ImageSize, bool) {
	tag := string(svgTag.Find(r.data))
	width, _ := parseSVGLength(svgAttribute(tag, svgWidth))
	height, _ := parseSVGLength(svgAttribute(tag, svgHeight))
	if width != 0 && height != 0 {
		return ImageSize{width, height}, true
	}
	viewBox, ok := svgAttributeMatch(tag, svgViewBox)
	if !ok {
		return ImageSize{}, false
	}
	box := svgSeparator.Split(jsonx.Trim(viewBox), -1)
	box = append(box, "", "", "") // missing numbers are invalid ones
	boxWidth, okWidth := parseSVGLength(box[2])
	boxHeight, okHeight := parseSVGLength(box[3])
	ratio := boxWidth / boxHeight
	if !okWidth || !okHeight {
		ratio = math.NaN()
	}
	switch {
	case width != 0:
		return ImageSize{width, math.Floor(width / ratio)}, true
	case height != 0:
		return ImageSize{math.Floor(height * ratio), height}, true
	}
	return ImageSize{boxWidth, boxHeight}, okWidth && okHeight
}

func svgAttribute(tag string, pattern *regexp.Regexp) string {
	value, _ := svgAttributeMatch(tag, pattern)
	return value
}

func svgAttributeMatch(tag string, pattern *regexp.Regexp) (string, bool) {
	match := pattern.FindStringSubmatch(tag)
	if match == nil {
		return "", false
	}
	return match[1] + match[2], true
}

// parseSVGLength returns a length in whole pixels.
func parseSVGLength(text string) (pixels float64, ok bool) {
	match := svgLength.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	value *= svgUnits[match[2]]
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, false
	}
	return jsRound(value), true
}
