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
func newVerifiedProxyTransport(base *http.Transport, proxyFor func(*http.Request) (*url.URL, error), guard func(context.Context, string, string) (string, error), requestCtx context.Context) *http.Transport {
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
		// net/http detaches the dial context from the request's cancellation and
		// deadline so a dial can finish for a future request. A proxy handshake is
		// different: it belongs to this request, so bind the dial to the request's
		// absolute deadline and cancellation for DNS, TCP, TLS and CONNECT.
		dialCtx, releaseDial := bindDialLifetime(dialCtx, requestCtx)
		defer releaseDial()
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

// bindDialLifetime combines the dial context's values with the request's
// cancellation and absolute deadline. net/http intentionally removes both from
// the dial context, which would let a silent proxy handshake outlive the cover
// request and the proxy concurrency slot.
func bindDialLifetime(dialCtx, requestCtx context.Context) (context.Context, context.CancelFunc) {
	if requestCtx == nil {
		requestCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(dialCtx)
	if deadline, ok := requestCtx.Deadline(); ok {
		if current, has := ctx.Deadline(); !has || deadline.Before(current) {
			deadlineCtx, deadlineCancel := context.WithDeadline(ctx, deadline)
			previousCancel := cancel
			ctx = deadlineCtx
			cancel = func() {
				deadlineCancel()
				previousCancel()
			}
		}
	}
	stopRequest := context.AfterFunc(requestCtx, cancel)
	return ctx, func() {
		stopRequest()
		cancel()
	}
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
	rawConn := conn
	// Closing the raw connection on request cancellation wakes a blocked TLS
	// handshake, CONNECT write, or CONNECT response read. The watcher is stopped
	// once the tunnel is established so the transport owns the data connection.
	stopWatch, watchClosed := closeConnOnCancel(ctx, rawConn)
	watchStopped := false
	established := false
	defer func() {
		if established {
			return
		}
		// Once stopWatch has reported true the cancellation callback is
		// guaranteed never to run, so watchClosed will never close; close the
		// socket directly instead of waiting on it.
		if watchStopped || stopWatch() {
			_ = rawConn.Close()
			return
		}
		<-watchClosed
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	if scheme == "https" {
		tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
		if originTLS != nil {
			tlsConfig = originTLS.Clone()
		}
		if tlsConfig.MinVersion == 0 {
			tlsConfig.MinVersion = tls.VersionTLS12
		}
		tlsConfig.ServerName = proxyURL.Hostname()
		// The tunnel speaks HTTP/1.1 CONNECT. An origin TLS config may advertise
		// h2 (or another ALPN), and inheriting it here would negotiate a protocol
		// whose framing cannot carry this CONNECT request.
		tlsConfig.NextProtos = []string{"http/1.1"}
		tlsConn := tls.Client(rawConn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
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
	if !stopWatch() {
		// The request deadline or cancellation won the race with tunnel setup.
		// Wait for the watcher to finish closing the connection before returning.
		<-watchClosed
		return nil, errors.New("verified proxy tunnel canceled")
	}
	watchStopped = true
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = rawConn.Close()
		return nil, errors.New("verified proxy tunnel canceled")
	}
	established = true
	// The proxy may have started delivering tunnel bytes in the same packet as
	// the CONNECT response. Keep the buffered reader attached so those bytes are
	// not lost.
	return &tunnelConn{Conn: conn, reader: reader}, nil
}

// closeConnOnCancel closes conn when ctx is canceled and reports a stop function
// plus a channel closed by the watcher. Callers use stop's false return to know
// that the connection was (or is being) closed and must not be reused.
func closeConnOnCancel(ctx context.Context, conn net.Conn) (func() bool, <-chan struct{}) {
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		close(closed)
	})
	return stop, closed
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
