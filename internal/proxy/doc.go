// Package proxy sends HTTP and WebSocket requests through proxy servers, or over
// a socket of their own without one.
//
// Every request dials a new TCP connection. Protocols differ in when a dial is
// complete: SOCKS5, Trojan and the handshakes below VLESS wait for the server,
// while HTTP CONNECT, Shadowsocks and VLESS itself only send their request. With
// those, a refusal surfaces when the first data is read, and the dial deadline
// does not cover it.
//
// Failures to reach the target are a [DialError].
package proxy
