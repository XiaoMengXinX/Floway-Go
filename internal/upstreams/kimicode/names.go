package kimicode

import (
	"regexp"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const space = `\t-\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
const version = `([Kk]\d+(?:\.\d+)?)`
const family = `([Pp][Rr][Ee][Vv][Ii][Ee][Ww]|[Cc][Oo][Dd][Ee]|[Pp][Rr][Oo])`
const highspeed = `[Hh][Ii][Gg][Hh][Ss][Pp][Ee][Ee][Dd]`

var (
	opaqueCodingID = regexp.MustCompile("^kimi-for-coding(?:-|$)")
	modelName      = regexp.MustCompile(`^` + version + `(?:[` + space + `]+` + family + `)?(?:[` + space + `]+(` + highspeed + `)(?:[` + space + `]+[^\r\n\x{2028}\x{2029}]*)?)?$`)
	labelPattern   = regexp.MustCompile(`^` + version + `(?:[` + space + `-]+` + family + `)?$`)
	brand          = regexp.MustCompile(`^[Kk][Ii][Mm][Ii](?:[` + space + `]+|$)`)
	speedLabel     = regexp.MustCompile(`(?:^|[` + space + `(-]+)` + highspeed + `\b(?s:.*)$`)
)

type ModelName struct{ Version, Family string }

func ParseModelName(display string) *ModelName {
	m := modelName.FindStringSubmatch(j.Trim(display))
	if m == nil {
		return nil
	}
	name := &ModelName{strings.ToLower(m[1]), strings.ToLower(m[2])}
	if name.Family == "preview" && m[3] != "" {
		return nil
	}
	return name
}

func PublicModelID(id, display string) string {
	if !opaqueCodingID.MatchString(id) {
		return "kimi-" + strings.TrimSuffix(id, "-highspeed")
	}
	name := ParseModelName(display)
	if name == nil {
		return ""
	}
	out := "kimi-" + name.Version
	if name.Family != "" {
		out += "-" + name.Family
	}
	return out
}

func ModelLabel(display string) (string, error) {
	name := brand.ReplaceAllString(j.Trim(display), "")
	name = j.Trim(speedLabel.ReplaceAllString(name, ""))
	if name == "" {
		return "", j.TypeErrorf("Kimi Code model display name must contain a model name")
	}
	if m := labelPattern.FindStringSubmatch(name); m != nil {
		name = "K" + m[1][1:]
		if f := m[2]; f != "" {
			name += " " + strings.ToUpper(f[:1]) + strings.ToLower(f[1:])
		}
	} else if len(name) > 1 && name[0] == 'k' && name[1] >= '0' && name[1] <= '9' {
		name = "K" + name[1:]
	}
	return "Kimi " + name, nil
}
