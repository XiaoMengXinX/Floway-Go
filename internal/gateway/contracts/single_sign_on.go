package contracts

import (
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	SingleSignOnProviderNameMaxLength = 64
	SingleSignOnSessionMaxHours       = 8760
)

func HasOpenIDScope(scopes string) bool {
	for scope := range strings.FieldsFuncSeq(scopes, j.IsSpace) {
		if scope == "openid" {
			return true
		}
	}
	return false
}
