// MCP Access relay: pairs the computer being helped with the helper's nvda-mcp server and forwards bytes.
//
// Everything the two sides say after pairing is end-to-end encrypted with keys the relay never sees, so this
// program cannot read screens, keys or anything else. It only matches the two sides by a room id (a hash of
// the access code), forwards their messages, and enforces limits so it cannot be abused or used to guess codes.
//
// Wire protocol, version 1, on one WebSocket per side:
//  1. The side sends a text message: {"v": 1, "role": "sharer" | "helper", "room": "<32 hex characters>"}.
//  2. The relay answers with text messages: {"type": "waiting", "expiresIn": seconds} to the sharer,
//     {"type": "paired"} to both, or {"type": "error", "code": ..., "message": ...} before closing.
//  3. After pairing, binary messages are forwarded unchanged to the other side; text messages are refused.
//  4. When one side leaves, the other is closed with code 4000.
//
// Run it behind a proxy that terminates TLS (nginx, Caddy, Apache, Cloudflare Tunnel), or with -tls-cert on its
// own. See the README: mcp-access-relay -listen 127.0.0.1:19470 -trust-proxy
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	protocolVersion = 1
	// The largest message either side may send: an encrypted bridge reply, such as a picture of a control.
	maxMessageBytes = 9 * 1024 * 1024
	helloTimeout    = 10 * time.Second
	// A session ends after this long even if both sides are still there; the add-on ends it sooner.
	maxSession = 3 * time.Hour
	// Each address may hold this many connections at once.
	maxConnectionsPerAddress = 8
	// A helper that names rooms that do not exist this often in a minute is refused for a while, so codes
	// cannot be guessed through the relay (they also cannot be guessed offline: about 93 bits).
	maxFailedJoinsPerMinute = 10
	pingInterval            = 20 * time.Second
	closePeerLeft           = websocket.StatusCode(4000)
	closeRefused            = websocket.StatusCode(4001)
)

var roomPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// How long a sharer's code waits for a helper.
const waitTime = 10 * time.Minute

type hello struct {
	V    int    `json:"v"`
	Role string `json:"role"`
	Room string `json:"room"`
}

// message is one whole message a side sent.
type message struct {
	kind websocket.MessageType
	data []byte
}

// readAll reads every message of conn into a channel, which is closed when the connection ends.
// One reader for the connection's whole life keeps pings answered while nothing else reads.
func readAll(ctx context.Context, conn *websocket.Conn) <-chan message {
	messages := make(chan message, 4)
	go func() {
		defer close(messages)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			select {
			case messages <- message{kind, data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages
}

type room struct {
	sharer         *websocket.Conn
	sharerMessages <-chan message
	helper         *websocket.Conn
	paired         chan struct{}
	closed         chan struct{}
	once           sync.Once
}

func (r *room) close() { r.once.Do(func() { close(r.closed) }) }

// Relay holds the rooms and the limits. Safe for concurrent use.
type Relay struct {
	ipHeader    string
	waitTime    time.Duration // waitTime, shorter in tests
	now         func() time.Time
	mu          sync.Mutex
	rooms       map[string]*room
	connections map[string]int
	failedJoins map[string][]time.Time
	sessions    int
}

// NewRelay makes a relay. ipHeader names the header the proxy in front puts each client's address in, such as
// X-Real-IP; "" counts the address that connected.
func NewRelay(ipHeader string) *Relay {
	return &Relay{
		ipHeader:    ipHeader,
		waitTime:    waitTime,
		now:         time.Now,
		rooms:       map[string]*room{},
		connections: map[string]int{},
		failedJoins: map[string][]time.Time{},
	}
}

// addressOf is who the limits count against: an IPv4 address, or an IPv6 /64, which one user usually holds whole.
// With ipHeader it is the address in that header, which the proxy in front must always set itself, so a client
// cannot choose it: X-Real-IP from nginx, Caddy or Apache, or CF-Connecting-IP from a Cloudflare Tunnel.
func (r *Relay) addressOf(req *http.Request) string {
	address := req.RemoteAddr
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	if real := strings.TrimSpace(req.Header.Get(r.ipHeader)); r.ipHeader != "" && real != "" {
		address = real
	}
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return address
	}
	if ip = ip.Unmap(); ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().String()
	}
	return ip.String()
}

// ServeHTTP accepts one side's WebSocket.
func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	address := r.addressOf(req)
	r.mu.Lock()
	if r.connections[address] >= maxConnectionsPerAddress {
		r.mu.Unlock()
		http.Error(w, "Too many connections from this address.", http.StatusTooManyRequests)
		return
	}
	r.connections[address]++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.connections[address]--
		if r.connections[address] == 0 {
			delete(r.connections, address)
		}
		r.mu.Unlock()
	}()
	// No compression: compressing secret data next to attacker-chosen data can leak it.
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	conn.SetReadLimit(maxMessageBytes)
	defer conn.CloseNow()
	ctx := req.Context()
	go keepAlive(ctx, conn)

	messages := readAll(ctx, conn)
	var first message
	var ok bool
	select {
	case first, ok = <-messages:
	case <-time.After(helloTimeout):
	}
	var h hello
	if !ok || first.kind != websocket.MessageText || json.Unmarshal(first.data, &h) != nil ||
		h.V != protocolVersion || (h.Role != "sharer" && h.Role != "helper") || !roomPattern.MatchString(h.Room) {
		refuse(ctx, conn, "badHello", "Expected a version 1 hello with a role and a room.")
		return
	}
	if h.Role == "sharer" {
		r.serveSharer(ctx, conn, messages, h.Room)
	} else {
		r.serveHelper(ctx, conn, messages, h.Room, address)
	}
}

func (r *Relay) serveSharer(ctx context.Context, conn *websocket.Conn, messages <-chan message, roomID string) {
	r.mu.Lock()
	if _, taken := r.rooms[roomID]; taken {
		r.mu.Unlock()
		refuse(ctx, conn, "roomTaken", "This code is already being shared. Make a new code.")
		return
	}
	rm := &room{sharer: conn, sharerMessages: messages, paired: make(chan struct{}), closed: make(chan struct{})}
	r.rooms[roomID] = rm
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.rooms[roomID] == rm {
			delete(r.rooms, roomID)
		}
		r.mu.Unlock()
		rm.close()
	}()
	if send(ctx, conn, map[string]any{"type": "waiting", "expiresIn": int(r.waitTime.Seconds())}) != nil {
		return
	}
	timer := time.NewTimer(r.waitTime)
	defer timer.Stop()
	// The sharer sends nothing until it is paired; the helper's side forwards its messages after that.
	select {
	case <-rm.paired:
		<-rm.closed
	case _, ok := <-messages:
		if ok {
			refuse(ctx, conn, "badMessage", "Nothing may be sent before a helper arrives.")
		}
	case <-timer.C:
		refuse(ctx, conn, "expired", "No helper used this code in time. Make a new code.")
	case <-ctx.Done():
	}
}

// isLimited forgets failed joins older than a minute and says whether address has too many left. Hold mu.
func (r *Relay) isLimited(address string) bool {
	cutoff := r.now().Add(-time.Minute)
	recent := slices.DeleteFunc(r.failedJoins[address], func(t time.Time) bool { return !t.After(cutoff) })
	if len(recent) == 0 {
		delete(r.failedJoins, address)
	} else {
		r.failedJoins[address] = recent
	}
	return len(recent) >= maxFailedJoinsPerMinute
}

func (r *Relay) serveHelper(ctx context.Context, conn *websocket.Conn, messages <-chan message, roomID, address string) {
	r.mu.Lock()
	if r.isLimited(address) {
		r.mu.Unlock()
		refuse(ctx, conn, "rateLimited", "Too many wrong codes. Wait a minute and try again.")
		return
	}
	rm := r.rooms[roomID]
	if rm == nil || rm.helper != nil {
		r.failedJoins[address] = append(r.failedJoins[address], r.now())
		r.mu.Unlock()
		refuse(ctx, conn, "noSuchRoom", "No computer is waiting with this code. Check it, or ask for a new one.")
		return
	}
	// The code is used up: nobody else can join this room, even after the session.
	rm.helper = conn
	r.sessions++
	r.mu.Unlock()
	defer rm.close()

	sessionCtx, cancel := context.WithTimeout(ctx, maxSession)
	defer cancel()
	// Marked paired before either side hears it, so the sharer's first message is always forwarded.
	close(rm.paired)
	for _, side := range []*websocket.Conn{rm.sharer, conn} {
		if send(sessionCtx, side, map[string]any{"type": "paired"}) != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	go func() { forward(sessionCtx, rm.sharerMessages, rm.sharer, conn); done <- struct{}{} }()
	go func() { forward(sessionCtx, messages, conn, rm.sharer); done <- struct{}{} }()
	<-done
	cancel()
	// Both at once: a close waits for the other end to answer, and neither side should wait for the other.
	var closing sync.WaitGroup
	for _, side := range []*websocket.Conn{rm.sharer, conn} {
		closing.Go(func() { _ = side.Close(closePeerLeft, "The session ended.") })
	}
	closing.Wait()
}

// forward copies whole binary messages from one side to the other until either side stops.
func forward(ctx context.Context, messages <-chan message, source, target *websocket.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-messages:
			if !ok {
				return
			}
			if m.kind != websocket.MessageBinary {
				// Only encrypted binary messages are forwarded after pairing; anything else ends the session.
				return
			}
			if target.Write(ctx, websocket.MessageBinary, m.data) != nil {
				return
			}
		}
	}
}

func keepAlive(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, pingInterval)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}
}

func send(ctx context.Context, conn *websocket.Conn, value map[string]any) error {
	data, _ := json.Marshal(value)
	return conn.Write(ctx, websocket.MessageText, data)
}

func refuse(ctx context.Context, conn *websocket.Conn, code, message string) {
	_ = send(ctx, conn, map[string]any{"type": "error", "code": code, "message": message})
	_ = conn.Close(closeRefused, code)
}

// certificateFiles serves the certificate in two PEM files and reads them again when either changes, so a
// renewed certificate is used without a restart. A renewal caught halfway written keeps the one before.
type certificateFiles struct {
	certPath, keyPath string
	mu                sync.Mutex
	stamp             string
	current           *tls.Certificate
}

func (c *certificateFiles) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	stamp := ""
	for _, path := range []string{c.certPath, c.keyPath} {
		if info, err := os.Stat(path); err == nil {
			stamp += fmt.Sprint(info.ModTime().UnixNano(), info.Size(), ";")
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil && stamp == c.stamp {
		return c.current, nil
	}
	certificate, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		if c.current != nil {
			return c.current, nil
		}
		return nil, err
	}
	c.current, c.stamp = &certificate, stamp
	return c.current, nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:19470", "address to listen on, such as :443 with -tls-cert")
	trustProxy := flag.Bool("trust-proxy", false, "the same as -ip-header X-Real-IP")
	ipHeader := flag.String("ip-header", "", "take each client's address from this header, which the proxy in front sets; "+
		"use it only when nothing but that proxy can reach -listen")
	certFile := flag.String("tls-cert", "", "serve TLS without a proxy, with this certificate chain (PEM file); "+
		"a renewed file is used without a restart")
	keyFile := flag.String("tls-key", "", "the private key of -tls-cert (PEM file)")
	flag.Parse()
	if *trustProxy && *ipHeader == "" {
		*ipHeader = "X-Real-IP"
	}
	if (*certFile == "") != (*keyFile == "") {
		log.Fatal("-tls-cert and -tls-key go together")
	}
	relay := NewRelay(*ipHeader)
	mux := http.NewServeMux()
	mux.Handle("/v1", relay)
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		for range time.Tick(time.Hour) {
			relay.mu.Lock()
			// Addresses that stopped guessing are forgotten, so the table cannot grow without end.
			for address := range relay.failedJoins {
				relay.isLimited(address)
			}
			// Counts only: the relay never sees or logs what is said.
			log.Printf("rooms waiting or active: %d, sessions so far: %d", len(relay.rooms), relay.sessions)
			relay.mu.Unlock()
		}
	}()
	var err error
	if *certFile != "" {
		certificates := &certificateFiles{certPath: *certFile, keyPath: *keyFile}
		if _, err := certificates.get(nil); err != nil {
			log.Fatal(err)
		}
		// TLS 1.3, which NVDA MCP's two sides require, and HTTP/1.1, where WebSockets start.
		server.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}, GetCertificate: certificates.get,
		}
		log.Printf("MCP Access relay on %s with TLS", *listen)
		err = server.ListenAndServeTLS("", "")
	} else {
		log.Printf("MCP Access relay on %s", *listen)
		err = server.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
