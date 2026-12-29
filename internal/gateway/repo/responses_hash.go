package repo

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/polyhash"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

type StoredOpenAIResponsesItem struct {
	ID, APIKeyID string
	Payload      *jsonx.Object
	ItemHash     string
	RefreshedAt  float64
}

func (item StoredOpenAIResponsesItem) Clone() StoredOpenAIResponsesItem {
	item.Payload = jsonx.Clone(item.Payload).(*jsonx.Object)
	return item
}

func ScopedOpenAIResponsesKey(key, id string) string { return key + "\x00" + id }
func (item StoredOpenAIResponsesItem) scopedKey() string {
	return ScopedOpenAIResponsesKey(item.APIKeyID, item.ID)
}

func CompareOpenAIResponsesItemsByFreshness(a, b StoredOpenAIResponsesItem) float64 {
	if delta := b.RefreshedAt - a.RefreshedAt; delta != 0 {
		return delta
	}
	return float64(collation.Compare(a.ID, b.ID))
}

const (
	responsesPolyHashDomain   = "floway:responses-content:v3"
	canonicalHashDomainPrefix = "floway:responses-canonical:v3\n"
	hashOutputPrefix          = "v3:"
)

type OpenAIResponsesContentHasher interface {
	protocol.Hasher
	NewBlobTextHasher() jsonx.TextHasher
	HashValue(jsonx.Value) (string, error)
	AssertSameItem(StoredOpenAIResponsesItem, StoredOpenAIResponsesItem) error
}

type responsesHasher struct{ key *polyhash.Key }

func NewOpenAIResponsesContentHasher(secret string) (OpenAIResponsesContentHasher, error) {
	h, err := newResponsesHasher(secret)
	if err != nil {
		return nil, err
	}
	return h, nil
}

func newResponsesHasher(secret string) (*responsesHasher, error) {
	subkey, err := DeriveServerSecretSubkey(secret, ResponsesContentDomain)
	if err != nil {
		return nil, err
	}
	key, err := polyhash.DeriveKey(subkey, responsesPolyHashDomain)
	if err != nil {
		return nil, err
	}
	return &responsesHasher{key}, nil
}

type blobTextHasher struct{ *polyhash.Hasher }

func (h *responsesHasher) NewBlobTextHasher() jsonx.TextHasher {
	return blobTextHasher{h.key.NewHasher(polyhash.Digest{})}
}

func (h blobTextHasher) UpdateUTF8(text string) error { return h.UpdateString(text) }
func (h blobTextHasher) Digest() string               { return h.Hasher.Digest().HashHex() }

type hashStream struct {
	*responsesHasher
	stream *polyhash.Hasher
}

func checkpointDigest(c protocol.HashCheckpoint) polyhash.Digest {
	if c == nil {
		return polyhash.Digest{}
	}
	return c.(polyhash.Digest)
}

func (h *responsesHasher) NewStream(initial protocol.HashCheckpoint) protocol.HashStream {
	return &hashStream{h, h.key.NewHasher(checkpointDigest(initial))}
}

func (h *responsesHasher) Finalize(c protocol.HashCheckpoint) string {
	return hashOutputPrefix + h.key.FinalizeHex(checkpointDigest(c))
}

func (s *hashStream) WriteBytes(data []byte) error { return s.stream.UpdateBytes(data) }
func (s *hashStream) WriteUTF8(text string) error  { return s.stream.UpdateString(text) }
func (s *hashStream) WriteCheckpoint(c protocol.HashCheckpoint) error {
	return s.stream.UpdateDigest(checkpointDigest(c))
}

func (s *hashStream) Checkpoint() protocol.HashCheckpoint { return s.stream.Digest() }
func (s *hashStream) Finalize() string                    { return s.responsesHasher.Finalize(s.Checkpoint()) }
func (s *hashStream) WriteBlob(blob jsonx.BlobRef) error {
	if blob.TextHash == "" && !blob.TextHashPresent {
		return fmt.Errorf("ExternalBlobRef %s has no precomputed textHash", blob.FileKey)
	}
	digest, err := polyhash.ParseDigestHex(blob.TextHash, blob.TextByteLength)
	if err != nil {
		return err
	}
	return s.stream.UpdateDigest(digest)
}

func validateStoredBlobHash(hex string, n int64) error {
	_, err := polyhash.ParseDigestHex(hex, n)
	return err
}

func (h *responsesHasher) HashValue(v jsonx.Value) (string, error) {
	stream := h.NewStream(nil)
	if err := stream.WriteBytes([]byte(canonicalHashDomainPrefix)); err != nil {
		return "", err
	}
	if err := protocol.WriteValue(stream, v); err != nil {
		return "", err
	}
	return stream.Finalize(), nil
}

func (h *responsesHasher) AssertSameItem(expected, actual StoredOpenAIResponsesItem) error {
	if expected.ID == actual.ID && expected.APIKeyID == actual.APIKeyID && expected.ItemHash == actual.ItemHash {
		if expected.Payload == actual.Payload {
			return nil
		}
		a, err := h.HashValue(expected.Payload)
		if err != nil {
			return err
		}
		b, err := h.HashValue(actual.Payload)
		if err != nil {
			return err
		}
		if a == b {
			return nil
		}
	}
	return errors.New("OpenAI Responses item id collision: " + expected.ID)
}
