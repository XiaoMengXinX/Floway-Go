package schemas

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const passkeyNameLimit = "Passkey name must be at most 64 characters"

var RenamePasskeyBody = z.Object(
	z.F("name", z.String().Trim().Min(1, "Passkey name is required").Refine(maxUTF16Length(contracts.PasskeyNameMaxLength), passkeyNameLimit)),
)

var challengeID = z.F("challengeId", z.String().Min(1).Refine(maxUTF16Length(128), "Too big: expected string to have <=128 characters"))

func passkeyResponse(response z.Schema) z.Field {
	return z.F("response", z.Object(
		z.F("id", z.String().Min(1)),
		z.F("rawId", z.String().Min(1)),
		z.F("type", z.Literal("public-key")),
		z.F("authenticatorAttachment", z.Enum("platform", "cross-platform").ExactOptional()),
		z.F("clientExtensionResults", z.Custom(j.IsObject, "clientExtensionResults must be an object")),
		z.F("response", response),
	))
}

var PasskeyRegistrationFinishBody = z.Object(challengeID,
	z.F("name", z.String().Trim().Refine(maxUTF16Length(contracts.PasskeyNameMaxLength), passkeyNameLimit).ExactOptional()),
	passkeyResponse(z.Object(
		z.F("clientDataJSON", z.String().Min(1)),
		z.F("attestationObject", z.String().Min(1)),
		z.F("authenticatorData", z.String().ExactOptional()),
		z.F("transports", z.Array(z.String()).ExactOptional()),
		z.F("publicKeyAlgorithm", z.Number().ExactOptional()),
		z.F("publicKey", z.String().ExactOptional()),
	)))

var PasskeyLoginFinishBody = z.Object(challengeID, passkeyResponse(z.Object(
	z.F("clientDataJSON", z.String().Min(1)),
	z.F("authenticatorData", z.String().Min(1)),
	z.F("signature", z.String().Min(1)),
	z.F("userHandle", z.String().ExactOptional()),
)))
