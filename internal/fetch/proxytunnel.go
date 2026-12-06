package fetch

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// newVerifiedProxyTransport clones a proxy-capable transport into one whose
// dialer owns both route selection and the CONNECT tunnel.
//
// The proxy function is still the configured one, so no_proxy and the selected
// upstream proxy keep their existing meaning. The difference is that the proxy
// function is consulted here, per connection, instead of by http.Transport: the
// transport therefore never hands the target hostname to an HTTP proxy. Every
// connection asks the DialGuard for the concrete target address and sends that
// address in CONNECT. TLS keeps using the request URL's hostname for SNI and
// certificate verification because the dialer returns a plain tunnel connection
// and the standard transport performs the handshake.
func newVerifiedProxyTransport(base *http.Transport, proxyFor func(*http.Request) (*url.URL, error), guard func(context.Context, string, string) (string, error)) *http.Transport {
	tunneled := base.Clone()
	tunneled.Proxy = nil
	// A custom TLS dialer would bypass the guard/tunnel split for HTTPS. Clear it
	// so every HTTPS connection goes through ConnDial -> TLS by the transport.
	tunneled.DialTLSContext = nil
	baseDial := tunneled.DialContext
	if baseDial == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		baseDial = dialer.DialContext
	}
	tunneled.DialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
		proxyURL, err := proxyFor(&http.Request{URL: &url.URL{Scheme: "https", Host: address}})
		if err != nil {
			return nil, errors.New("proxy selection failed")
		}
		validated, err := guard(dialCtx, network, address)
		if err != nil {
			// The guard's error is deliberately generic; it names neither the URL
			// nor an address that failed the policy.
			return nil, errors.New("verified proxy target rejected")
		}
		if strings.TrimSpace(validated) == "" {
			// A verified tunnel must name a concrete address; falling back to the
			// hostname would hand resolution back to the proxy.
			return nil, errors.New("verified proxy target rejected")
		}
		validatedHost, _, splitErr := net.SplitHostPort(validated)
		if splitErr != nil || net.ParseIP(strings.Trim(validatedHost, "[]")) == nil {
			// The CONNECT authority must be an IP literal. Accepting a hostname here
			// would let the proxy resolve it after the guard's check.
			return nil, errors.New("verified proxy target rejected")
		}
		if proxyURL == nil {
			// no_proxy (or a disabled proxy) bypasses the proxy for this hop. The
			// direct connection still goes to the address the guard approved.
			return baseDial(dialCtx, network, validated)
		}
		return dialVerifiedTunnel(dialCtx, network, proxyURL, validated, baseDial, base.TLSClientConfig)
	}
	return tunneled
}

// dialVerifiedTunnel opens a CONNECT tunnel to target through proxyURL. target
// must already be the concrete, policy-approved ip:port. The proxy only ever
// sees that authority; it cannot resolve the hostname to a different peer.
func dialVerifiedTunnel(ctx context.Context, network string, proxyURL *url.URL, target string, baseDial func(context.Context, string, string) (net.Conn, error), originTLS *tls.Config) (net.Conn, error) {
	scheme := strings.ToLower(proxyURL.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("verified proxy route has an unsupported scheme")
	}
	proxyAddress := proxyURL.Host
	if _, _, err := net.SplitHostPort(proxyAddress); err != nil {
		if scheme == "https" {
			proxyAddress = net.JoinHostPort(proxyURL.Hostname(), "443")
		} else {
			proxyAddress = net.JoinHostPort(proxyURL.Hostname(), "80")
		}
	}
	conn, err := baseDial(ctx, network, proxyAddress)
	if err != nil {
		return nil, errors.New("verified proxy connection failed")
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if scheme == "https" {
		tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
		if originTLS != nil {
			tlsConfig = originTLS.Clone()
		}
		tlsConfig.ServerName = proxyURL.Hostname()
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, errors.New("verified proxy TLS handshake failed")
		}
		conn = tlsConn
	}
	authorization := ""
	if proxyURL.User != nil {
		username := proxyURL.User.Username()
		proxyPass, _ := proxyURL.User.Password()
		authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+proxyPass))
	}
	var request strings.Builder
	request.WriteString("CONNECT " + target + " HTTP/1.1\r\n")
	request.WriteString("Host: " + target + "\r\n")
	if authorization != "" {
		request.WriteString("Proxy-Authorization: " + authorization + "\r\n")
	}
	request.WriteString("\r\n")
	if _, err := io.WriteString(conn, request.String()); err != nil {
		_ = conn.Close()
		return nil, errors.New("verified proxy request failed")
	}
	reader := bufio.NewReaderSize(conn, 8<<10)
	statusLine, err := readProxyLine(reader, 1024)
	if err != nil {
		_ = conn.Close()
		return nil, errors.New("verified proxy response failed")
	}
	fields := strings.SplitN(statusLine, " ", 3)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/1.") {
		_ = conn.Close()
		return nil, errors.New("verified proxy response failed")
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil || status != http.StatusOK {
		_ = conn.Close()
		return nil, errors.New("verified proxy tunnel refused")
	}
	headerBytes := len(statusLine)
	for {
		line, err := readProxyLine(reader, 16<<10-headerBytes)
		if err != nil {
			_ = conn.Close()
			return nil, errors.New("verified proxy response failed")
		}
		headerBytes += len(line)
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	_ = conn.SetDeadline(time.Time{})
	// The proxy may have started delivering tunnel bytes in the same packet as
	// the CONNECT response. Keep the buffered reader attached so those bytes are
	// not lost.
	return &tunnelConn{Conn: conn, reader: reader}, nil
}

// readProxyLine reads one bounded line. A proxy response is not allowed to make
// the process allocate an unbounded header line.
func readProxyLine(reader *bufio.Reader, limit int) (string, error) {
	if limit <= 0 {
		return "", errors.New("proxy response headers are too large")
	}
	var line []byte
	for len(line) < limit {
		b, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		line = append(line, b)
		if b == '\n' {
			return string(line), nil
		}
	}
	return "", errors.New("proxy response line is too long")
}

type tunnelConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *tunnelConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
