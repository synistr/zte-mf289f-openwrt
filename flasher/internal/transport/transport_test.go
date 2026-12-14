package transport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// startMockSSHServer spins up a minimal in-process SSH server accepting empty password auth
// (mimicking OpenWrt Dropbear in initramfs) and dispatching commands via handler.
func startMockSSHServer(t *testing.T, handler func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int) (host string, port int, cleanup func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		NoClientAuth: true,
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					if handler == nil {
						// Simulate a peer that answers the handshake but never opens the channel.
						timer := time.AfterFunc(2*time.Second, func() { _ = sc.Close() })
						_ = sc.Wait()
						timer.Stop()
						return
					}
					ch, chReqs, err := newChan.Accept()
					if err != nil {
						continue
					}
					go func(channel ssh.Channel, in <-chan *ssh.Request) {
						defer channel.Close()
						for req := range in {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							if len(req.Payload) < 4 {
								_ = req.Reply(false, nil)
								continue
							}
							clen := binary.BigEndian.Uint32(req.Payload[:4])
							cmd := string(req.Payload[4 : 4+clen])
							_ = req.Reply(true, nil)
							rc := handler(cmd, channel, channel, channel.Stderr())
							var status [4]byte
							binary.BigEndian.PutUint32(status[:], uint32(rc))
							_, _ = channel.SendRequest("exit-status", false, status[:])
							return
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() { _ = ln.Close() }
}

func TestSSHChannelOpenRespectsCommandTimeout(t *testing.T) {
	host, port, stop := startMockSSHServer(t, nil)
	defer stop()
	r := NewSSHRunner(SSHConfig{Host: host, Port: port, CommandTimeout: 300 * time.Millisecond})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := r.Run(ctx, "echo hello")
	if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed >= 1500*time.Millisecond {
		t.Fatalf("channel open returned %v after %v", err, elapsed)
	}
}

func TestSSHRunnerRunStreamUpload(t *testing.T) {
	var uploaded []byte
	host, port, stop := startMockSSHServer(t, func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int {
		switch {
		case cmd == "echo hello":
			_, _ = io.WriteString(stdout, "hello\n")
			return 0
		case cmd == "fail42":
			_, _ = io.WriteString(stderr, "boom\n")
			return 42
		case cmd == "bin":
			_, _ = stdout.Write([]byte{0x00, 0xd0, 0x0d, 0xfe, 0xed, 0xff})
			return 0
		case strings.HasPrefix(cmd, "cat > "):
			data, _ := io.ReadAll(stdin)
			uploaded = data
			return 0
		default:
			return 1
		}
	})
	defer stop()

	var fp string
	r := NewSSHRunner(SSHConfig{
		Host:           host,
		Port:           port,
		User:           "root",
		ConnectTimeout: 5 * time.Second,
		OnHostKey:      func(f string) { fp = f },
	})

	ctx := context.Background()
	res, err := r.Run(ctx, "echo hello")
	if err != nil || res.ExitCode != 0 || res.Stdout != "hello\n" {
		t.Fatalf("Run echo failed: res=%+v err=%v", res, err)
	}
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("expected SHA256 host key fingerprint, got %q", fp)
	}

	res, err = r.Run(ctx, "fail42")
	if err != nil || res.ExitCode != 42 || strings.TrimSpace(res.Stderr) != "boom" {
		t.Fatalf("Run fail42 mismatch: res=%+v err=%v", res, err)
	}

	var binBuf bytes.Buffer
	res, err = r.Stream(ctx, "bin", &binBuf)
	if err != nil || res.ExitCode != 0 || !bytes.Equal(binBuf.Bytes(), []byte{0x00, 0xd0, 0x0d, 0xfe, 0xed, 0xff}) {
		t.Fatalf("Stream binary mismatch: res=%+v err=%v bytes=%x", res, err, binBuf.Bytes())
	}

	// Test UploadFile binary-safe streaming
	tmpDir := t.TempDir()
	src := filepath.Join(tmpDir, "payload.bin")
	payload := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x0a}, 8192)
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	wantMD5 := md5.Sum(payload)
	var lastSent int64
	sz, gotMD5, _, err := r.UploadFile(ctx, src, "/tmp/test.bin", func(sent, total int64) {
		lastSent = sent
	})
	if err != nil {
		t.Fatalf("UploadFile failed: %v", err)
	}
	if sz != int64(len(payload)) || lastSent != sz || gotMD5 != hex.EncodeToString(wantMD5[:]) || !bytes.Equal(uploaded, payload) {
		t.Fatalf("UploadFile mismatch: sz=%d gotMD5=%s uploadedLen=%d", sz, gotMD5, len(uploaded))
	}

	// Test UploadBytes
	scriptBytes := []byte("#!/bin/sh\necho ok\n")
	bsz, bmd5, _, err := r.UploadBytes(ctx, scriptBytes, "/tmp/test.sh")
	if err != nil {
		t.Fatalf("UploadBytes failed: %v", err)
	}
	wantScriptMD5 := md5.Sum(scriptBytes)
	if bsz != int64(len(scriptBytes)) || bmd5 != hex.EncodeToString(wantScriptMD5[:]) || !bytes.Equal(uploaded, scriptBytes) {
		t.Fatalf("UploadBytes mismatch: sz=%d md5=%s", bsz, bmd5)
	}

	// Test WaitForTCP
	if err := WaitForTCP(ctx, host, port, 50*time.Millisecond); err != nil {
		t.Fatalf("WaitForTCP failed: %v", err)
	}
}

func TestSSHRunnerKeepaliveDetectsHalfOpenPeerAndPreservesOutput(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Simulate a router whose sysupgrade prints the commencement marker and then
	// goes completely silent (ignoring keepalive@openssh.com without sending TCP FIN).
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer sc.Close()
		// Intentionally do NOT reply to global keepalive requests to mimic a half-open peer.
		go func() {
			for range reqs {
				<-release
				return
			}
		}()
		for newChan := range chans {
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				return
			}
			go func(channel ssh.Channel, in <-chan *ssh.Request) {
				defer channel.Close()
				for req := range in {
					if req.Type == "exec" {
						_ = req.Reply(true, nil)
						_, _ = io.WriteString(channel.Stderr(), "Commencing upgrade. Closing all shell sessions.\n")
						<-release
						return
					}
				}
			}(ch, chReqs)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	r := NewSSHRunner(SSHConfig{
		Host:              addr.IP.String(),
		Port:              addr.Port,
		User:              "root",
		ConnectTimeout:    2 * time.Second,
		CommandTimeout:    10 * time.Second,
		KeepAliveInterval: 40 * time.Millisecond,
		KeepAliveCountMax: 2,
	})

	start := time.Now()
	res, runErr := r.Run(context.Background(), "sysupgrade -n /tmp/openwrt-sysupgrade.bin")
	elapsed := time.Since(start)
	if runErr == nil {
		t.Fatal("expected keepalive disconnect error on silent peer")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("keepalive took too long (%v); should not wait for CommandTimeout", elapsed)
	}
	if res == nil || !strings.Contains(res.Stderr, "Commencing upgrade. Closing all shell sessions.") {
		t.Fatalf("captured stderr was lost on keepalive disconnect: res=%+v err=%v", res, runErr)
	}
}

func TestLANRelayServer(t *testing.T) {
	srv, err := NewLANRelayServer("127.0.0.1", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	u := srv.RegisterBytes("hello.sh", "text/plain", []byte("#!/bin/sh\necho hi\n"))
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "#!/bin/sh\necho hi\n" {
		t.Fatalf("GET relay mismatch: status=%d body=%q", resp.StatusCode, string(body))
	}

	// Wrong token must 404
	resp404, err := http.Get(srv.BaseURL() + "/wrongtoken/hello.sh")
	if err != nil {
		t.Fatal(err)
	}
	resp404.Body.Close()
	if resp404.StatusCode != 404 {
		t.Fatalf("expected 404 for wrong token, got %d", resp404.StatusCode)
	}

	// Upload hook
	var received []byte
	putURL := srv.RegisterUploadHook("upload/", func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})
	req, _ := http.NewRequest(http.MethodPut, putURL+"mtd00.bin", bytes.NewReader([]byte{1, 2, 3, 4}))
	putResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != 200 || !bytes.Equal(received, []byte{1, 2, 3, 4}) {
		t.Fatalf("PUT relay mismatch: status=%d received=%x", putResp.StatusCode, received)
	}
}

func TestShellQuote(t *testing.T) {
	got := ShellQuote("a'b c")
	if got != `'a'\''b c'` {
		t.Fatalf("unexpected ShellQuote: %s", got)
	}
}
