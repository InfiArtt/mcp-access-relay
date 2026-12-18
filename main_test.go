package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const testRoom = "0123456789abcdef0123456789abcdef"

// startRelay serves a new relay, changed first by each of configure while nothing else can see it.
func startRelay(t *testing.T, configure ...func(*Relay)) (*Relay, string) {
	t.Helper()
	relay := NewRelay("")
	for _, change := range configure {
		change(relay)
	}
	server := httptest.NewServer(relay)
	t.Cleanup(server.Close)
	return relay, "ws" + strings.TrimPrefix(server.URL, "http") + "/v1"
}

func dial(t *testing.T, url, role, room string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(maxMessageBytes)
	t.Cleanup(func() { conn.CloseNow() })
	hello, _ := json.Marshal(map[string]any{"v": 1, "role": role, "room": room})
	if err := conn.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	return conn
}

func readJSON(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kind, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if kind != websocket.MessageText {
		t.Fatalf("expected text, got %v", kind)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func pair(t *testing.T, url string) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	sharer := dial(t, url, "sharer", testRoom)
	if got := readJSON(t, sharer)["type"]; got != "waiting" {
		t.Fatalf("sharer got %v", got)
	}
	helper := dial(t, url, "helper", testRoom)
	if got := readJSON(t, helper)["type"]; got != "paired" {
		t.Fatalf("helper got %v", got)
	}
	if got := readJSON(t, sharer)["type"]; got != "paired" {
		t.Fatalf("sharer got %v", got)
	}
	return sharer, helper
}

func TestPairedSidesExchangeBinaryMessages(t *testing.T) {
	_, url := startRelay(t)
	sharer, helper := pair(t, url)
	ctx := context.Background()
	// The sharer speaks first, right after hearing "paired".
	if err := sharer.Write(ctx, websocket.MessageBinary, []byte("sharer key")); err != nil {
		t.Fatal(err)
	}
	if err := helper.Write(ctx, websocket.MessageBinary, []byte("helper key")); err != nil {
		t.Fatal(err)
	}
	if _, data, err := helper.Read(ctx); err != nil || string(data) != "sharer key" {
		t.Fatalf("helper got %q, %v", data, err)
	}
	if _, data, err := sharer.Read(ctx); err != nil || string(data) != "helper key" {
		t.Fatalf("sharer got %q, %v", data, err)
	}
	big := make([]byte, 5*1024*1024)
	if err := sharer.Write(ctx, websocket.MessageBinary, big); err != nil {
		t.Fatal(err)
	}
	if _, data, err := helper.Read(ctx); err != nil || len(data) != len(big) {
		t.Fatalf("large message: %d bytes, %v", len(data), err)
	}
}

func TestWhenOneSideLeavesTheOtherIsClosedAndTheCodeIsGone(t *testing.T) {
	relay, url := startRelay(t)
	sharer, helper := pair(t, url)
	helper.Close(websocket.StatusNormalClosure, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := sharer.Read(ctx)
	if websocket.CloseStatus(err) != closePeerLeft {
		t.Fatalf("sharer closed with %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	relay.mu.Lock()
	rooms := len(relay.rooms)
	relay.mu.Unlock()
	if rooms != 0 {
		t.Fatalf("%d rooms left", rooms)
	}
}

func TestACodeCanBeUsedOnlyOnce(t *testing.T) {
	_, url := startRelay(t)
	pair(t, url)
	second := dial(t, url, "helper", testRoom)
	if reply := readJSON(t, second); reply["code"] != "noSuchRoom" {
		t.Fatalf("second helper got %v", reply)
	}
}

func TestOnlyOneSharerPerCode(t *testing.T) {
	_, url := startRelay(t)
	first := dial(t, url, "sharer", testRoom)
	readJSON(t, first)
	second := dial(t, url, "sharer", testRoom)
	if reply := readJSON(t, second); reply["code"] != "roomTaken" {
		t.Fatalf("second sharer got %v", reply)
	}
}

func TestGuessingCodesIsRateLimited(t *testing.T) {
	_, url := startRelay(t)
	for i := range maxFailedJoinsPerMinute {
		guess := dial(t, url, "helper", strings.Repeat("a", 31)+string("0123456789"[i]))
		if reply := readJSON(t, guess); reply["code"] != "noSuchRoom" {
			t.Fatalf("guess %d got %v", i, reply)
		}
		guess.CloseNow()
	}
	limited := dial(t, url, "helper", testRoom)
	if reply := readJSON(t, limited); reply["code"] != "rateLimited" {
		t.Fatalf("got %v", reply)
	}
}

func TestBadHellosAreRefused(t *testing.T) {
	_, url := startRelay(t)
	for _, room := range []string{"short", strings.Repeat("G", 32), testRoom + "00"} {
		conn := dial(t, url, "helper", room)
		if reply := readJSON(t, conn); reply["code"] != "badHello" {
			t.Fatalf("room %q got %v", room, reply)
		}
	}
	conn := dial(t, url, "admin", testRoom)
	if reply := readJSON(t, conn); reply["code"] != "badHello" {
		t.Fatalf("role admin got %v", reply)
	}
}

func TestTextAfterPairingEndsTheSession(t *testing.T) {
	_, url := startRelay(t)
	sharer, helper := pair(t, url)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := helper.Write(ctx, websocket.MessageText, []byte(`{"not": "encrypted"}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sharer.Read(ctx); websocket.CloseStatus(err) != closePeerLeft {
		t.Fatalf("sharer got %v", err)
	}
}

func TestUnusedCodesExpire(t *testing.T) {
	_, url := startRelay(t, func(relay *Relay) { relay.waitTime = 200 * time.Millisecond })
	sharer := dial(t, url, "sharer", testRoom)
	readJSON(t, sharer)
	if reply := readJSON(t, sharer); reply["code"] != "expired" {
		t.Fatalf("got %v", reply)
	}
}

func TestConnectionsPerAddressAreCapped(t *testing.T) {
	_, url := startRelay(t)
	for i := range maxConnectionsPerAddress {
		room := strings.Repeat("b", 31) + string("0123456789"[i])
		readJSON(t, dial(t, url, "sharer", room))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, url, nil); err == nil {
		t.Fatal("one connection too many was accepted")
	}
}

func TestBehindNginxTheAddressComesFromXRealIPOnly(t *testing.T) {
	request := httptest.NewRequest("GET", "/v1", nil)
	request.RemoteAddr = "127.0.0.1:50000"
	// Anyone reaching nginx without Cloudflare can send CF-Connecting-IP; nginx always sets X-Real-IP.
	request.Header.Set("CF-Connecting-IP", "203.0.113.9")
	request.Header.Set("X-Real-IP", "36.85.10.20")
	if got := NewRelay("X-Real-IP").addressOf(request); got != "36.85.10.20" {
		t.Fatalf("got %q, want X-Real-IP", got)
	}
	if got := NewRelay("").addressOf(request); got != "127.0.0.1" {
		t.Fatalf("without -ip-header, headers must be ignored, got %q", got)
	}
	request.Header.Del("X-Real-IP")
	if got := NewRelay("X-Real-IP").addressOf(request); got != "127.0.0.1" {
		t.Fatalf("without X-Real-IP got %q", got)
	}
}

func TestIPv6AddressesShareLimitsPerSlash64(t *testing.T) {
	relay := NewRelay("")
	address := func(remote string) string {
		request := httptest.NewRequest("GET", "/v1", nil)
		request.RemoteAddr = remote
		return relay.addressOf(request)
	}
	first, second := address("[2001:db8:1:2::1]:443"), address("[2001:db8:1:2:ffff::9]:443")
	if first != "2001:db8:1:2::/64" || first != second {
		t.Fatalf("one /64 gave %q and %q", first, second)
	}
	if other := address("[2001:db8:1:3::1]:443"); other == first {
		t.Fatalf("another /64 shares limits: %q", other)
	}
	if got := address("[::ffff:36.85.10.20]:443"); got != "36.85.10.20" {
		t.Fatalf("IPv4-mapped address gave %q", got)
	}
}

func TestOldFailedJoinsAreForgotten(t *testing.T) {
	relay := NewRelay("")
	now := time.Now()
	relay.now = func() time.Time { return now }
	for range maxFailedJoinsPerMinute {
		relay.failedJoins["36.85.10.20"] = append(relay.failedJoins["36.85.10.20"], now)
	}
	if !relay.isLimited("36.85.10.20") {
		t.Fatal("not limited after too many wrong codes")
	}
	now = now.Add(time.Minute + time.Second)
	if relay.isLimited("36.85.10.20") {
		t.Fatal("still limited a minute later")
	}
	if len(relay.failedJoins) != 0 {
		t.Fatalf("%d addresses still remembered", len(relay.failedJoins))
	}
}

func TestThroughACloudflareTunnelTheAddressComesFromCFConnectingIP(t *testing.T) {
	request := httptest.NewRequest("GET", "/v1", nil)
	request.RemoteAddr = "127.0.0.1:50000"
	request.Header.Set("CF-Connecting-IP", "2001:db8:5:6::7")
	request.Header.Set("X-Real-IP", "203.0.113.9")
	if got := NewRelay("CF-Connecting-IP").addressOf(request); got != "2001:db8:5:6::/64" {
		t.Fatalf("got %q", got)
	}
}

// writeCertificate writes a fresh self-signed certificate with this serial, and its key.
func writeCertificate(t *testing.T, certPath, keyPath string, serial int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for path, block := range map[string]*pem.Block{
		certPath: {Type: "CERTIFICATE", Bytes: der},
		keyPath:  {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		// Each write a second later, as a renewal would be, so the change shows in the time.
		later := time.Now().Add(time.Duration(serial) * time.Second)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
	}
}

func TestARenewedCertificateIsUsedWithoutARestart(t *testing.T) {
	folder := t.TempDir()
	certPath, keyPath := filepath.Join(folder, "cert.pem"), filepath.Join(folder, "key.pem")
	files := &certificateFiles{certPath: certPath, keyPath: keyPath}
	serialOf := func() int64 {
		t.Helper()
		certificate, err := files.get(nil)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := x509.ParseCertificate(certificate.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return parsed.SerialNumber.Int64()
	}
	writeCertificate(t, certPath, keyPath, 1)
	if got := serialOf(); got != 1 {
		t.Fatalf("serial %d", got)
	}
	writeCertificate(t, certPath, keyPath, 2)
	if got := serialOf(); got != 2 {
		t.Fatalf("after renewal, serial %d", got)
	}
	// A renewal caught halfway: the key file is not a key yet.
	if err := os.WriteFile(keyPath, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := serialOf(); got != 2 {
		t.Fatalf("a broken renewal replaced the certificate: serial %d", got)
	}
	if _, err := (&certificateFiles{certPath: certPath, keyPath: keyPath}).get(nil); err == nil {
		t.Fatal("a broken certificate was accepted at start")
	}
}
