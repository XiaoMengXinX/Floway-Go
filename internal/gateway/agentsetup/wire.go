package agentsetup

import (
	"crypto/rand"
	"encoding/base64"
	"io"
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type (
	AgentSetupRecord              = shared.AgentSetupRecord
	AgentSetupRepository          = shared.AgentSetupRepository
	AgentSetupMutation            = shared.AgentSetupMutation
	AgentSetupRenewal             = shared.AgentSetupMutation
	AgentSetupTokenCollisionError = shared.AgentSetupTokenCollisionError
)

const (
	tokenLength           = 43
	setupLeaseTTLMS       = 300000
	setupTokenMaxAttempts = 5
)

var (
	AgentSetupTokenPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{` + strconv.Itoa(tokenLength) + `}[^\n\r\x{2028}\x{2029}]*$`)
	AgentSetupCreateBody         = zodx.Object(zodx.F("apiKeyId", zodx.String().Min(1)))
	AgentSetupUpdateBody         = zodx.Object(
		zodx.F("token", zodx.String().Min(1)),
		zodx.F("configuration", shared.AgentSetupConfigurationSchema),
		zodx.F("expectedRevision", zodx.Number().Int().NonNegative()),
	)
	AgentSetupHeartbeatBody = zodx.Object(zodx.F("token", zodx.String().Min(1)))
)

func GenerateAgentSetupToken(random io.Reader) (string, error) {
	if random == nil {
		random = rand.Reader
	}
	var entropy [32]byte
	if _, err := io.ReadFull(random, entropy[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(entropy[:]), nil
}

func withFreshToken(random io.Reader, insert func(string) (*AgentSetupRecord, error)) (*AgentSetupRecord, error) {
	for attempt := 1; ; attempt++ {
		token, err := GenerateAgentSetupToken(random)
		if err != nil {
			return nil, err
		}
		record, err := insert(token)
		_, collision := err.(*AgentSetupTokenCollisionError)
		if attempt == setupTokenMaxAttempts || !collision {
			return record, err
		}
	}
}
