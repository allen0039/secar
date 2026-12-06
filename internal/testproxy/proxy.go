package testproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Server is an offline HTTP forward/CONNECT proxy used by tests.
type Server struct {
	URL           string
	Username      string
	Password      string
	Hits          atomic.Int64
	ConnectHits   atomic.Int64
	ForwardTarget string
	ConnectTarget string

	server   *httptest.Server
	mu       sync.Mutex
	lastAuth string
	tlsProto string

	connectMu         sync.Mutex
	lastConnectTarget string
}

func New() *Server {
	proxy := &Server{}
	proxy.server = httptest.NewServer(http.HandlerFunc(proxy.handle))
	proxy.URL = proxy.server.URL
	return proxy
}

func NewTLS() *Server {
	return NewTLSWithNextProtos()
}

// NewTLSWithNextProtos starts an HTTPS proxy that advertises the given ALPN
// protocols. Tests use it to prove the CONNECT request is sent over HTTP/1.1
// even when an inherited origin TLS config advertises h2.
func NewTLSWithNextProtos(nextProtos ...string) *Server {
	proxy := &Server{}
	proxy.server = httptest.NewUnstartedServer(http.HandlerFunc(proxy.handle))
	proxy.server.TLS = &tls.Config{NextProtos: nextProtos}
	proxy.server.StartTLS()
	proxy.URL = proxy.server.URL
	return proxy
}

func (s *Server) Close() {
	if s != nil && s.server != nil {
		s.server.Close()
	}
}

// Certificate returns the TLS certificate of an HTTPS proxy, for tests that
// need to trust it.
func (s *Server) Certificate() *x509.Certificate {
	if s == nil || s.server == nil {
		return nil
	}
	return s.server.Certificate()
}

func (s *Server) LastAuthorization() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAuth
}

// LastTLSProtocol reports the ALPN protocol negotiated with the most recent
// HTTPS proxy connection.
func (s *Server) LastTLSProtocol() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tlsProto
}

// LastConnectTarget reports the authority of the most recent CONNECT request.
// Tests use it to prove that the tunnel destination is the address the caller
// validated rather than a hostname the proxy had to resolve.
func (s *Server) LastConnectTarget() string {
	s.connectMu.Lock()
	defer s.connectMu.Unlock()
	return s.lastConnectTarget
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if r.TLS != nil {
		s.mu.Lock()
		s.tlsProto = r.TLS.NegotiatedProtocol
		s.mu.Unlock()
	}
	if s.Username != "" {
		auth := r.Header.Get("Proxy-Authorization")
		s.mu.Lock()
		s.lastAuth = auth
		s.mu.Unlock()
		if !validBasic(auth, s.Username, s.Password) {
			w.Header().Set("Proxy-Authenticate", `Basic realm="test"`)
			http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
			return
		}
	}
	if r.Method == http.MethodConnect {
		s.ConnectHits.Add(1)
		s.forwardConnect(w, r)
		return
	}
	s.Hits.Add(1)
	s.forwardHTTP(w, r)
}

func (s *Server) forwardConnect(w http.ResponseWriter, r *http.Request) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unavailable", http.StatusInternalServerError)
		return
	}
	target := r.Host
	s.connectMu.Lock()
	s.lastConnectTarget = target
	s.connectMu.Unlock()
	if s.ConnectTarget != "" {
		target = s.ConnectTarget
	}
	upstream, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}
	client, _, err := hijacker.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() {
		defer client.Close()
		defer upstream.Close()
		_, _ = io.Copy(upstream, client)
	}()
	_, _ = io.Copy(client, upstream)
}

func (s *Server) forwardHTTP(w http.ResponseWriter, r *http.Request) {
	outbound := r.Clone(context.Background())
	outbound.RequestURI = ""
	outbound.Header = r.Header.Clone()
	outbound.Header.Del("Proxy-Authorization")
	outbound.Header.Del("Proxy-Connection")
	if s.ForwardTarget != "" {
		replacement, err := url.Parse(s.ForwardTarget)
		if err != nil {
			http.Error(w, "invalid proxy target", http.StatusBadGateway)
			return
		}
		outbound.URL.Scheme = replacement.Scheme
		outbound.URL.Host = replacement.Host
		outbound.Host = replacement.Host
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}).Do(outbound)
	if err != nil {
		http.Error(w, "proxy upstream error", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for key, values := range response.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func validBasic(header, username, password string) bool {
	const prefix = "Basic "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(decoded), ":")
	return ok && user == username && pass == password
}

// SOCKS5 is a minimal no-auth SOCKS5 test server. It records the requested
// address type so tests can distinguish local DNS from remote DNS.
type SOCKS5 struct {
	Address  string
	LastATYP byte
	LastAddr string
	Username string
	Password string
	// Target optionally overrides the destination for hermetic tests where the
	// requested hostname is intentionally not resolvable on the machine.
	Target string

	listener net.Listener
	mu       sync.Mutex
	closing  chan struct{}
}

func NewSOCKS5() (*SOCKS5, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &SOCKS5{Address: listener.Addr().String(), listener: listener, closing: make(chan struct{})}
	go server.serve()
	return server, nil
}

func (s *SOCKS5) Close() {
	if s == nil {
		return
	}
	select {
	case <-s.closing:
	default:
		close(s.closing)
	}
	_ = s.listener.Close()
}

func (s *SOCKS5) RequestedAddress() (byte, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastATYP, s.LastAddr
}

func (s *SOCKS5) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *SOCKS5) handleConn(client net.Conn) {
	defer client.Close()
	reader := bufio.NewReader(client)
	header := make([]byte, 2)
	if _, err := io.ReadFull(reader, header); err != nil || header[0] != 5 {
		return
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(reader, methods); err != nil {
		return
	}
	wantMethod := byte(0)
	if s.Username != "" {
		wantMethod = 2
	}
	found := false
	for _, method := range methods {
		if method == wantMethod {
			found = true
		}
	}
	if !found {
		_, _ = client.Write([]byte{5, 0xff})
		return
	}
	_, _ = client.Write([]byte{5, wantMethod})
	if wantMethod == 2 {
		if !s.readAuth(reader, client) {
			return
		}
	}
	request := make([]byte, 4)
	if _, err := io.ReadFull(reader, request); err != nil || request[0] != 5 || request[1] != 1 {
		return
	}
	var host string
	switch request[3] {
	case 1:
		raw := make([]byte, 4)
		if _, err := io.ReadFull(reader, raw); err != nil {
			return
		}
		host = net.IP(raw).String()
	case 3:
		length := make([]byte, 1)
		if _, err := io.ReadFull(reader, length); err != nil {
			return
		}
		raw := make([]byte, int(length[0]))
		if _, err := io.ReadFull(reader, raw); err != nil {
			return
		}
		host = string(raw)
	case 4:
		raw := make([]byte, 16)
		if _, err := io.ReadFull(reader, raw); err != nil {
			return
		}
		host = net.IP(raw).String()
	default:
		_, _ = client.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(reader, portBytes); err != nil {
		return
	}
	s.mu.Lock()
	s.LastATYP = request[3]
	s.LastAddr = host
	s.mu.Unlock()

	target := net.JoinHostPort(host, fmt.Sprintf("%d", binary.BigEndian.Uint16(portBytes)))
	if s.Target != "" {
		target = s.Target
	}
	upstream, err := net.DialTimeout("tcp", target, 2*time.Second)
	if err != nil {
		_, _ = client.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	_, _ = client.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, reader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
}

func (s *SOCKS5) readAuth(reader *bufio.Reader, client net.Conn) bool {
	version := make([]byte, 2)
	if _, err := io.ReadFull(reader, version); err != nil || version[0] != 1 {
		return false
	}
	user := make([]byte, int(version[1]))
	if _, err := io.ReadFull(reader, user); err != nil {
		return false
	}
	length := make([]byte, 1)
	if _, err := io.ReadFull(reader, length); err != nil {
		return false
	}
	pass := make([]byte, int(length[0]))
	if _, err := io.ReadFull(reader, pass); err != nil {
		return false
	}
	if string(user) != s.Username || string(pass) != s.Password {
		_, _ = client.Write([]byte{1, 1})
		return false
	}
	_, _ = client.Write([]byte{1, 0})
	return true
}
