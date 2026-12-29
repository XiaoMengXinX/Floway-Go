package shared

// Config describes a proxy server. There is one implementation per protocol.
type Config interface {
	// Kind names the protocol.
	Kind() string
	// Address returns the part common to all protocols.
	Address() Server
}

// Server is a proxy server by name and address.
type Server struct {
	Name string // for display
	Host string // IPv6 addresses are in brackets
	Port int
}

// Address returns s. Configurations inherit it.
func (s Server) Address() Server { return s }

// The configurations. A nil pointer is an absent option, which can differ from
// an empty one.
type (
	// HTTP is a proxy that supports the CONNECT method.
	HTTP struct {
		Server
		TLS      bool // of the connection to the proxy
		Username *string
		Password *string
	}
	// SOCKS5 is a proxy as in RFC 1928.
	SOCKS5 struct {
		Server
		Username *string
		Password *string
	}
	// Shadowsocks uses one of the AEAD methods of 2018.
	Shadowsocks struct {
		Server
		Method   string
		Password string
	}
	// Shadowsocks2022 uses one of the methods of SIP022.
	Shadowsocks2022 struct {
		Server
		Method         string
		PasswordBase64 string // the pre-shared key; decoded when dialing
	}
	// Trojan is a Trojan server.
	Trojan struct {
		Server
		Password      string
		SNI           *string // Host if absent
		AllowInsecure *bool
	}
	// VLESSTCP is VLESS over TLS.
	VLESSTCP struct {
		Server
		UUID string
	}
	// VLESSWebSocket is VLESS over a WebSocket over TLS.
	VLESSWebSocket struct {
		Server
		UUID   string
		Path   string
		WSHost *string // the Host field of the upgrade; Host if absent
	}
	// REALITY is VLESS over REALITY.
	REALITY struct {
		Server
		UUID       string
		PublicKey  string // base64url
		ServerName string
		ShortID    *string // hex
	}
)

func (*HTTP) Kind() string            { return "http" }
func (*SOCKS5) Kind() string          { return "socks5" }
func (*Shadowsocks) Kind() string     { return "ss" }
func (*Shadowsocks2022) Kind() string { return "ss2022" }
func (*Trojan) Kind() string          { return "trojan" }
func (*VLESSTCP) Kind() string        { return "vless-tcp" }
func (*VLESSWebSocket) Kind() string  { return "vless-ws" }
func (*REALITY) Kind() string         { return "reality" }
