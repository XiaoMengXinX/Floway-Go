package chatgpt

import (
	"github.com/google/uuid"

	oa "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

const (
	sessionIDNamespace  = "3f6d8a52-91b4-4c0e-8d2a-7e5b0c1f9a64"
	sessionIDHashDomain = "floway:chatgpt-session-id:v1\n"
)

func ContentSessionID(hasher oa.Hasher, value any) (string, error) {
	stream := hasher.NewStream(nil)
	if err := stream.WriteBytes([]byte(sessionIDHashDomain)); err != nil {
		return "", err
	}
	if err := oa.WriteValue(stream, value); err != nil {
		return "", err
	}
	namespace, err := uuid.Parse(sessionIDNamespace)
	if err != nil {
		return "", err
	}
	id := uuid.NewSHA1(namespace, []byte(stream.Finalize()))
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id.String(), nil
}

func UUIDV7() string {
	id, err := uuid.NewV7()
	if err != nil {
		panic(err)
	}
	return id.String()
}

var randomUUID = func() string {
	id, err := uuid.NewRandom()
	if err != nil {
		panic(err)
	}
	return id.String()
}
