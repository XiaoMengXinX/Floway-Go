package host

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"math/big"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func webCrypto() *jsonx.Object {
	return object("random", callback(func(_ context.Context, a []any) (any, error) {
		size := integer(a[0])
		if size < 0 || size > 65536 {
			return nil, errors.New("The requested length exceeds 65,536 bytes")
		}
		b := make([]byte, size)
		rand.Read(b)
		return b, nil
	}), "uuid", callback(func(context.Context, []any) (any, error) { return uuid.NewString(), nil }),
		"subtle", asyncCallback(subtleCrypto))
}

func hashType(name string) crypto.Hash {
	switch name {
	case "SHA-1":
		return crypto.SHA1
	case "SHA-256":
		return crypto.SHA256
	case "SHA-384":
		return crypto.SHA384
	case "SHA-512":
		return crypto.SHA512
	}
	return 0
}
func bytesOf(v any) []byte { b, _ := v.([]byte); return b }

func subtleCrypto(_ context.Context, a []any) (any, error) {
	op := str(a[0])
	options := asObject(a[1])
	name := str(options.Field("name"))
	hash := hashType(str(options.Field("hash")))
	handle, _ := a[2].(goHandle)
	key := handle.value
	data := bytesOf(a[3])
	extra := bytesOf(a[4])
	switch op {
	case "digest":
		hash = hashType(name)
		if hash != 0 {
			h := hash.New()
			h.Write(data)
			return h.Sum(nil), nil
		}
	case "import":
		if options.Field("format") == "pkcs8" {
			priv, err := x509.ParsePKCS8PrivateKey(data)
			if err != nil {
				return nil, err
			}
			return goHandle{priv}, nil
		}
		if options.Field("format") == "spki" {
			pub, err := x509.ParsePKIXPublicKey(data)
			if err != nil {
				return nil, err
			}
			return goHandle{pub}, nil
		}
		return goHandle{data}, nil
	case "export":
		switch options.Field("format") {
		case "pkcs8":
			return x509.MarshalPKCS8PrivateKey(key)
		case "spki":
			return x509.MarshalPKIXPublicKey(key)
		case "raw":
			if k, ok := key.([]byte); ok {
				return k, nil
			}
		case "jwk":
			enc := base64.RawURLEncoding.EncodeToString
			switch k := key.(type) {
			case *ecdsa.PublicKey:
				b, err := k.Bytes()
				if err != nil {
					return nil, err
				}
				n := len(b) / 2
				return object("kty", "EC", "crv", k.Curve.Params().Name, "x", enc(b[1:1+n]), "y", enc(b[1+n:])), nil
			case []byte:
				return object("kty", "oct", "k", enc(k)), nil
			}
		}
	case "generate":
		switch name {
		case "ECDSA":
			curves := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}
			if c := curves[str(options.Field("namedCurve"))]; c != nil {
				priv, err := ecdsa.GenerateKey(c, rand.Reader)
				if err != nil {
					return nil, err
				}
				return []any{goHandle{priv}, goHandle{&priv.PublicKey}}, nil
			}
		case "RSASSA-PKCS1-V1_5":
			priv, err := rsa.GenerateKey(rand.Reader, integer(options.Field("modulusLength")))
			if err != nil {
				return nil, err
			}
			return []any{goHandle{priv}, goHandle{&priv.PublicKey}}, nil
		}
	case "sign", "verify":
		if hash == 0 {
			break
		}
		h := hash.New()
		h.Write(data)
		digest := h.Sum(nil)
		switch k := key.(type) {
		case []byte:
			if name != "HMAC" {
				break
			}
			mac := hmac.New(hash.New, k)
			mac.Write(data)
			signature := mac.Sum(nil)
			if op == "verify" {
				return hmac.Equal(signature, extra), nil
			}
			return signature, nil
		case *ecdsa.PrivateKey:
			x, y, err := ecdsa.Sign(rand.Reader, k, digest)
			if err != nil {
				return nil, err
			}
			size := (k.Curve.Params().BitSize + 7) / 8
			buf := make([]byte, 2*size)
			x.FillBytes(buf[:size])
			y.FillBytes(buf[size:])
			return buf, nil
		case *ecdsa.PublicKey:
			size := (k.Curve.Params().BitSize + 7) / 8
			return len(extra) == 2*size && ecdsa.Verify(k, digest, new(big.Int).SetBytes(extra[:size]), new(big.Int).SetBytes(extra[size:])), nil
		case *rsa.PrivateKey:
			return rsa.SignPKCS1v15(rand.Reader, k, hash, digest)
		case *rsa.PublicKey:
			return rsa.VerifyPKCS1v15(k, hash, digest, extra) == nil, nil
		}
	case "derive":
		if hash == 0 {
			break
		}
		n := integer(options.Field("length")) / 8
		salt := bytesOf(options.Field("salt"))
		switch name {
		case "PBKDF2":
			return pbkdf2.Key(hash.New, string(bytesOf(key)), salt, integer(options.Field("iterations")), n)
		case "HKDF":
			return hkdf.Key(hash.New, bytesOf(key), salt, string(bytesOf(options.Field("info"))), n)
		}
	case "encrypt", "decrypt":
		if name != "AES-GCM" {
			break
		}
		block, err := aes.NewCipher(bytesOf(key))
		if err != nil {
			return nil, err
		}
		iv, aad := bytesOf(options.Field("iv")), bytesOf(options.Field("additionalData"))
		gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
		if err != nil {
			return nil, err
		}
		if op == "encrypt" {
			return gcm.Seal(nil, iv, data, aad), nil
		}
		return gcm.Open(nil, iv, data, aad)
	}
	return nil, errors.New("Unrecognized algorithm name")
}

const cryptoSource = `
const cryptoKeys=new WeakMap();
const algName=x=>String(x?.name??x).toUpperCase();
function algorithm(x){const result={...typeof x==="object"?x:{},name:algName(x)};if(x?.hash)result.hash={name:algName(x.hash)};return result}
class CryptoKey{
 #type;#algorithm;#extractable;#usages;
 constructor(token,type,algorithm,extractable,usages,handle){
  checkConstructor(token);
  this.#type=type;this.#algorithm=algorithm;this.#extractable=extractable;this.#usages=usages;
  cryptoKeys.set(this,handle)
 }
 get type(){return this.#type}
 get algorithm(){return this.#algorithm}
 get extractable(){return this.#extractable}
 get usages(){return this.#usages}
}
async function subtle(op,alg,k,content,extra){
 const a=algorithm(alg);
 if(k&&op!=="export"&&a.name!==k.algorithm.name)throw new DOMException("Unable to use this key to "+op,"InvalidAccessError");
 a.hash=a.hash?.name??k?.algorithm.hash?.name;
 for(const key of ["iv","additionalData","salt","info"])if(a[key])a[key]=bytes(a[key]);
 try{
  const result=await go.crypto.subtle(op,a,cryptoKeys.get(k),bytes(content),bytes(extra));
  return result instanceof Uint8Array?result.buffer:result
 }catch(e){
  if(e.message==="Unrecognized algorithm name")throw new DOMException(e.message,"NotSupportedError");
  throw new DOMException("The operation failed for an operation-specific reason","OperationError")
 }
}
class SubtleCrypto{
 constructor(token){checkConstructor(token)}
 digest(a,b){return subtle("digest",a,null,b)}
 async importKey(format,data,alg,extractable,usages){
  const a=algorithm(alg);
  if(format==="jwk")data=go.json.decodeCanonicalBase64url(data.k);
  const k=await subtle("import",{...a,format},null,data);
  return new CryptoKey(hostToken,format==="pkcs8"?"private":format==="spki"?"public":"secret",a,extractable,usages,k)
 }
 async exportKey(format,key){
  if(!key.extractable)throw new DOMException("key is not extractable","InvalidAccessError");
  const result=await subtle("export",{...key.algorithm,format},key);
  if(format==="jwk"){result.ext=key.extractable;result.key_ops=key.usages}
  return result
 }
 async generateKey(alg,extractable,usages){
  const a=algorithm(alg);
  const [priv,pub]=await subtle("generate",a);
  return {privateKey:new CryptoKey(hostToken,"private",a,extractable,usages.filter(x=>x==="sign"),priv),publicKey:new CryptoKey(hostToken,"public",a,true,usages.filter(x=>x==="verify"),pub)}
 }
 sign(a,k,b){return subtle("sign",a,k,b)}
 verify(a,k,s,b){return subtle("verify",a,k,b,s)}
 encrypt(a,k,b){return subtle("encrypt",a,k,b)}
 decrypt(a,k,b){return subtle("decrypt",a,k,b)}
 deriveBits(a,k,length){return subtle("derive",{...algorithm(a),length},k)}
}
class Crypto{
 #subtle;
 constructor(token){checkConstructor(token);this.#subtle=new SubtleCrypto(hostToken)}
 get subtle(){return this.#subtle}
 randomUUID(){return go.crypto.uuid()}
 getRandomValues(v){
  if(!ArrayBuffer.isView(v))throw new TypeError("Failed to execute 'getRandomValues' on 'Crypto': 1st argument is not an ArrayBufferView.");
  if(v.byteLength>65536)throw new DOMException("The requested length exceeds 65,536 bytes","QuotaExceededError");
  bytes(v).set(go.crypto.random(v.byteLength));return v
 }
}
for(const ctor of [Crypto,CryptoKey,SubtleCrypto])webClass(ctor);
const webCrypto=new Crypto(hostToken);
Object.defineProperty(globalThis,"crypto",{get:()=>webCrypto,enumerable:true,configurable:true});
webGlobals({Crypto,CryptoKey,SubtleCrypto});
`
